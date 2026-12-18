// Go 多显示器录像的原生选区预载：把主进程推来的物理像素帧变成浏览器能录的流。
//
// 平时什么都不做。页面调用 window.openNativeVideoRegion(config) 才开始向主进程要画面：
//   GET /_capture/<token>/frame  200 = JPEG 一帧（选区尺寸；指针已由 helper 合成进去，特效由原录制页叠加），
//                                204 = 与上一帧相同；其它状态一律当失败，不拿旧帧冒充新帧。
//   GET /_capture/<token>/audio  原始 48kHz / 16bit / 小端 / 双声道 PCM，每包 180ms（6 个 30ms 块）。
// 返回 { stream, close() }：视频轨来自 canvas.captureStream(30)，音轨来自
// AudioContext + MediaStreamDestination。不用 getDisplayMedia，也不碰麦克风（混音归页面）。
// 开录之后出错的，在轨道上派发 ended（录像页就是这么认「采集被收回」的）并自行清理。
(() => {
  if (typeof window === 'undefined' || !window) return;
  if (typeof window.openNativeVideoRegion === 'function') return;

  const VIDEO_FPS = 30;
  const FRAME_INTERVAL_MS = Math.round(1000 / VIDEO_FPS);
  const FIRST_FRAME_TIMEOUT_MS = 4000;
  const FIRST_AUDIO_TIMEOUT_MS = 4000;
  const AUDIO_RATE = 48000;
  const AUDIO_CHANNELS = 2;
  const AUDIO_BYTES_PER_FRAME = AUDIO_CHANNELS * 2;
  const AUDIO_PACKET_MAX_BYTES = AUDIO_RATE * AUDIO_BYTES_PER_FRAME; // 一秒的量，再多当路由不对
  const AUDIO_LEAD_SEC = 0.5;      // 排期目标：一块 180ms，留 0.5s 领先垫住取包抖动
  const AUDIO_MAX_LEAD_SEC = 1.5;  // 有界缓冲：已经排到这么前面就丢新包
  const TOKEN = /^[A-Za-z0-9][A-Za-z0-9-]{0,127}$/; // 本轮随机 token：字母数字与连字符
  const MAX_SIDE = 4096;
  const MAX_PIXELS = 3840 * 2160;

  const now = () => {
    try {
      if (typeof performance !== 'undefined' && typeof performance.now === 'function') return performance.now();
    } catch (error) { /* 退回 Date.now */ }
    return Date.now();
  };

  function normalize(config) {
    if (!config || typeof config !== 'object') throw new Error('缺少原生选区配置');
    const token = config.nativeRegion;
    if (typeof token !== 'string' || !TOKEN.test(token)) throw new Error('原生选区凭证无效');
    const selection = config.selection && typeof config.selection === 'object' ? config.selection : {};
    const width = selection.width;
    const height = selection.height;
    if (!Number.isInteger(width) || !Number.isInteger(height) || width <= 0 || height <= 0) {
      throw new Error('原生选区尺寸无效');
    }
    if (width > MAX_SIDE || height > MAX_SIDE || width * height > MAX_PIXELS) {
      throw new Error('原生选区尺寸超出上限');
    }
    const plan = config.plan && typeof config.plan === 'object' ? config.plan : {};
    return { token, width, height, wantSystem: plan.wantSystem === true };
  }

  async function open(config) {
    const target = normalize(config);
    const frameBytes = target.width * target.height * 4;
    const base = '/_capture/' + encodeURIComponent(target.token);

    const canvas = document.createElement('canvas');
    canvas.width = target.width;
    canvas.height = target.height;
    const ctx2d = canvas.getContext('2d');
    if (!ctx2d) throw new Error('无法建立原生选区画布');

    const stream = canvas.captureStream(VIDEO_FPS);
    const videoTrack = stream && typeof stream.getVideoTracks === 'function' ? stream.getVideoTracks()[0] : null;
    if (!videoTrack) throw new Error('未取得原生选区视频轨');

    const abort = new AbortController();
    const sleepers = new Map(); // id -> resolve：停的时候连睡着的循环一起叫醒
    const sources = new Set();

    let stopped = false;
    let handedOut = false; // 流交出去之前出错就靠 open 的 rejection 报，不往页面上派 ended
    let paintTimer = 0;
    let lastBitmap = null;  // 最近一帧解码结果；204 静帧或没新帧时靠它按 30fps 重画
    let audioCtx = null;
    let audioDest = null;
    let nextAudioAt = 0;
    // 声音体检数（只记数字，不记内容）：取回来的包、排进 AudioContext 的、因领先太多丢掉的，
    // 以及第一包/最后一包的测得晒点。结束时随录制页诊断一起交，看声音在哪一段断。
    let audioPackets = 0, audioScheduled = 0, audioSkipped = 0, audioFirstAt = 0, audioLastAt = 0;
    // 取帧体检（只记数）：拉了多少次、一次 fetch 平均/最长多久、解码并画到画布平均多久。
    let framePulls = 0, frameDrawn = 0, framePullMs = 0, framePullMax = 0, framePaintMs = 0;

    const sleep = (ms) => new Promise((resolve) => {
      const id = setTimeout(() => { sleepers.delete(id); resolve(); }, Math.max(1, ms));
      sleepers.set(id, resolve);
    });

    const ownedTracks = () => {
      try { return typeof stream.getTracks === 'function' ? stream.getTracks() : []; } catch (error) { return []; }
    };

    function stop(kind) {
      if (stopped) return;
      stopped = true;
      // 页面停轨时马上关原生采集，不等编码结果通过桥返回。
      try { Promise.resolve(window.mygo?.call('video.EndNative', target.token)).catch(() => {}); } catch {}
      try { abort.abort(); } catch (error) { /* 已经断开 */ }
      if (paintTimer) { clearInterval(paintTimer); paintTimer = 0; }
      for (const [id, resolve] of sleepers) { clearTimeout(id); resolve(); }
      sleepers.clear();
      try { window.removeEventListener('pagehide', onPageHide); } catch (error) { /* 页面已在卸 */ }
      const tracked = ownedTracks();
      if (kind === 'error' && handedOut) {
        // 开录之后才断：录像页只认轨道上的 ended，派完它自己收尾。
        for (const track of tracked) {
          try { track.dispatchEvent(new Event('ended')); } catch (error) { /* 页面自己会清 */ }
        }
      }
      for (const track of tracked) { try { track.stop(); } catch (error) { /* 已停 */ } }
      for (const source of sources) { try { source.disconnect(); } catch (error) { /* 已断 */ } }
      sources.clear();
      if (audioCtx) {
        try { Promise.resolve(audioCtx.close()).catch(() => {}); } catch (error) { /* 已关 */ }
        audioCtx = null;
      }
      audioDest = null;
      releaseBitmap(lastBitmap);
      lastBitmap = null;
    }

    const fail = () => stop('error');

    function onPageHide() { stop('pagehide'); }
    window.addEventListener('pagehide', onPageHide);

    function releaseBitmap(bitmap) {
      if (!bitmap || typeof bitmap.close !== 'function') return;
      try { bitmap.close(); } catch (error) { /* 已关 */ }
    }

    function paint() {
      if (!lastBitmap) return false;
      ctx2d.drawImage(lastBitmap, 0, 0);
      return true;
    }

    // 帧数据是 helper 编好的 JPEG：用 createImageBitmap 在浏览器里解回，再 drawImage 上画布。
    async function decodeFrame(blob) {
      if (typeof createImageBitmap !== 'function') throw new Error('当前环境不能解码原生选区帧');
      const bitmap = await createImageBitmap(blob);
      if (!bitmap || bitmap.width !== target.width || bitmap.height !== target.height) {
        releaseBitmap(bitmap);
        throw new Error('原生选区帧尺寸不对');
      }
      return bitmap;
    }

    async function pullFrame(signal) {
      const response = await fetch(base + '/frame', { cache: 'no-store', signal });
      if (!response) throw new Error('原生选区取帧没有响应');
      if (response.status === 204) return null; // 静帧复用：画面交给上一帧
      if (response.status !== 200) throw new Error('原生选区取帧失败（HTTP ' + response.status + '）');
      const blob = typeof response.blob === 'function' ? await response.blob() : null;
      const size = blob && typeof blob.size === 'number' ? blob.size : -1;
      if (size <= 0 || size > frameBytes) throw new Error('原生选区帧大小不对（' + size + '）');
      return blob;
    }

    async function pullAudio(signal) {
      const response = await fetch(base + '/audio', { cache: 'no-store', signal });
      if (!response) throw new Error('原生选区取声没有响应');
      if (response.status === 204) return null;
      if (response.status !== 200) throw new Error('原生选区取声失败（HTTP ' + response.status + '）');
      const buffer = typeof response.arrayBuffer === 'function' ? await response.arrayBuffer() : null;
      const length = buffer && typeof buffer.byteLength === 'number' ? buffer.byteLength : 0;
      if (!length) throw new Error('原生选区声音包是空的');
      if (length % AUDIO_BYTES_PER_FRAME !== 0) throw new Error('原生选区声音包长度不对（' + length + '）');
      if (length > AUDIO_PACKET_MAX_BYTES) throw new Error('原生选区声音包过大（' + length + '）');
      audioPackets += 1;
      return new Uint8Array(buffer);
    }

    function scheduleAudio(packet) {
      const frames = packet.byteLength / AUDIO_BYTES_PER_FRAME;
      if (frames < 1) return false;
      const buffer = audioCtx.createBuffer(AUDIO_CHANNELS, frames, AUDIO_RATE);
      const view = new DataView(packet.buffer, packet.byteOffset, packet.byteLength);
      for (let channel = 0; channel < AUDIO_CHANNELS; channel += 1) {
        const data = buffer.getChannelData(channel);
        const offset = channel * 2;
        for (let i = 0; i < frames; i += 1) data[i] = view.getInt16(i * 4 + offset, true) / 32768;
      }
      const at = Math.max(nextAudioAt, audioCtx.currentTime + 0.05);
      if (at - audioCtx.currentTime > AUDIO_MAX_LEAD_SEC) { audioSkipped += 1; return false; } // 有界：排太满就丢这一包，不无限攒
      const source = audioCtx.createBufferSource();
      source.buffer = buffer;
      source.connect(audioDest);
      source.onended = () => { sources.delete(source); };
      source.start(at);
      sources.add(source);
      nextAudioAt = at + frames / AUDIO_RATE;
      audioScheduled += 1;
      const atNow = now();
      if (!audioFirstAt) audioFirstAt = atNow;
      audioLastAt = atNow;
      return true;
    }

    // 声音现在的状态：AudioContext 时间、排期到哪、收到/排出/丢了多少包、最后一包多久前。
    const audioStats = () => ({
      state: audioCtx ? String(audioCtx.state) : 'none',
      ctxMs: audioCtx ? Math.round(audioCtx.currentTime * 1000) : 0,
      nextMs: Math.round(nextAudioAt * 1000),
      packets: audioPackets, scheduled: audioScheduled, skipped: audioSkipped,
      firstAtMs: audioFirstAt ? Math.round(audioFirstAt) : 0,
      lastAgeMs: audioLastAt ? Math.round(now() - audioLastAt) : -1,
      framePulls, frameDrawn,
      framePullAvgMs: framePulls ? Math.round(framePullMs / framePulls) : -1,
      framePullMaxMs: Math.round(framePullMax),
      framePaintAvgMs: frameDrawn ? Math.round(framePaintMs / frameDrawn) : -1,
    });

    // 取帧：每轮只发一个请求，上次回来再排下一次，节奏压在 30/s 以内。
    async function runVideo() {
      let startedAt = now();
      while (!stopped) {
        let blob = null;
        const pullStart = now();
        try { blob = await pullFrame(abort.signal); } catch (error) { if (!stopped) fail(); return; }
        const pulledAt = now();
        if (stopped) return;
        if (blob) {
          let bitmap = null;
          try { bitmap = await decodeFrame(blob); } catch (error) { if (!stopped) fail(); return; }
          if (stopped) { releaseBitmap(bitmap); return; }
          try { ctx2d.drawImage(bitmap, 0, 0); } catch (error) { releaseBitmap(bitmap); if (!stopped) fail(); return; }
          releaseBitmap(lastBitmap);
          lastBitmap = bitmap;
          frameDrawn += 1;
          framePaintMs += now() - pulledAt;
        }
        framePulls += 1;
        framePullMs += pulledAt - pullStart;
        if (pulledAt - pullStart > framePullMax) framePullMax = pulledAt - pullStart;
        const wait = FRAME_INTERVAL_MS - (now() - startedAt);
        if (wait > 0) await sleep(wait);
        startedAt = now();
      }
    }

    // 取声：按已排期量决定还收不收，跟画面各走各的（平行、互不阻塞）。
    async function runAudio() {
      while (!stopped) {
        const lead = nextAudioAt - audioCtx.currentTime;
        if (lead >= AUDIO_LEAD_SEC) {
          await sleep(Math.min(500, (lead - AUDIO_LEAD_SEC) * 1000));
          continue;
        }
        let packet = null;
        try { packet = await pullAudio(abort.signal); } catch (error) { if (!stopped) fail(); return; }
        if (stopped) return;
        if (!packet) { await sleep(FRAME_INTERVAL_MS); continue; }
        try { scheduleAudio(packet); } catch (error) { if (!stopped) fail(); return; }
      }
    }

    try {
      // 首帧：真的画上一帧才算开始；超时按失败算，不拿黑屏或旧画面冒充。
      const frameDeadline = now() + FIRST_FRAME_TIMEOUT_MS;
      for (;;) {
        if (stopped) throw new Error('原生选区已停止');
        let blob = null;
        try { blob = await pullFrame(abort.signal); } catch (error) {
          if (stopped) throw new Error('原生选区已停止');
          throw error;
        }
        if (blob) {
          const bitmap = await decodeFrame(blob);
          if (stopped) { releaseBitmap(bitmap); throw new Error('原生选区已停止'); }
          releaseBitmap(lastBitmap);
          lastBitmap = bitmap;
          ctx2d.drawImage(lastBitmap, 0, 0);
        }
        if (lastBitmap) break;
        if (now() >= frameDeadline) throw new Error('原生选区首帧未到');
        await sleep(FRAME_INTERVAL_MS);
      }

      if (target.wantSystem) {
        const AudioCtor = window.AudioContext || window.webkitAudioContext;
        if (typeof AudioCtor !== 'function') throw new Error('当前环境不支持声音采集');
        audioCtx = new AudioCtor({ sampleRate: AUDIO_RATE });
        try { await audioCtx.resume(); } catch (error) { /* 下面按 state 判 */ }
        if (audioCtx.state !== 'running') throw new Error('无法启动原生选区声音');
        audioDest = audioCtx.createMediaStreamDestination();
        const audioTrack = audioDest.stream && typeof audioDest.stream.getAudioTracks === 'function'
          ? audioDest.stream.getAudioTracks()[0] : null;
        if (!audioTrack) throw new Error('未取得原生选区音轨');
        stream.addTrack(audioTrack);

        // 开始前确保首包：要系统声却拿不到声音，就该明确失败，而不是悄悄录成无声。
        const audioDeadline = now() + FIRST_AUDIO_TIMEOUT_MS;
        while (!nextAudioAt) {
          if (stopped) throw new Error('原生选区已停止');
          let packet = null;
          try { packet = await pullAudio(abort.signal); } catch (error) {
            if (stopped) throw new Error('原生选区已停止');
            throw error;
          }
          if (packet) scheduleAudio(packet);
          if (nextAudioAt) break;
          if (now() >= audioDeadline) throw new Error('原生选区首包声音未到');
          await sleep(FRAME_INTERVAL_MS);
        }
        void runAudio();
      }

      // 静帧维持：没有新画面时也按 30fps 重画最后一帧，captureStream 才会持续出帧。
      paintTimer = setInterval(() => {
        if (stopped) return;
        try { paint(); } catch (error) { fail(); }
      }, FRAME_INTERVAL_MS);
      void runVideo();
    } catch (error) {
      stop('error');
      throw error;
    }

    // 把画布也交出去：录制页直接拿来当帧源（省掉 <video> 元素那道解码/转发，也省一层 captureStream）。
    handedOut = true;
    return { stream, close: () => stop('closed'), audioStats, canvas };
  }

  window.openNativeVideoRegion = open;
})();
