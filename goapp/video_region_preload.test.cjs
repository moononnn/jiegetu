// 离屏验证 video_region_preload.js：vm 里给假 window / 假 fetch / 假画布与假 AudioContext，
// 不真采屏、不开浏览器窗口。只验预载自己的行为：何时开始取、帧怎么进轨道、声音怎么排、
// 出错和关闭怎么收尾。
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');

const preload = fs.readFileSync(path.join(__dirname, 'video_region_preload.js'), 'utf8');

const TOKEN = 'mz7kq2-9f4ta';
const FRAME_URL = `/_capture/${TOKEN}/frame`;
const AUDIO_URL = `/_capture/${TOKEN}/audio`;
const SIZE = { width: 8, height: 6 };
const FRAME_BYTES = SIZE.width * SIZE.height * 4;
const FRAME_SIZE = 96; // 假 JPEG：只要有大小、不超过原像素字节上限就行
const AUDIO_RATE = 48000;

const settle = () => new Promise((resolve) => setImmediate(resolve));

function bufferOf(length, fill = 0) {
  const buffer = new ArrayBuffer(length);
  if (fill) new Uint8Array(buffer).fill(fill);
  return buffer;
}

function frameResponse(status = 200, size = FRAME_SIZE) {
  return { status, async blob() { return { size }; } };
}

function stillResponse() {
  return { status: 204 };
}

function pcmPacket(ms, left, right) {
  const frames = Math.round((AUDIO_RATE * ms) / 1000);
  const buffer = new ArrayBuffer(frames * 4);
  const view = new DataView(buffer);
  for (let i = 0; i < frames; i += 1) {
    view.setInt16(i * 4, left, true);
    view.setInt16(i * 4 + 2, right, true);
  }
  return buffer;
}

function audioResponse(ms = 30) {
  return { status: 200, async arrayBuffer() { return pcmPacket(ms, 1000, -1000); } };
}

function abortError() {
  const error = new Error('取帧被放弃');
  error.name = 'AbortError';
  return error;
}

// 假时钟：预载只用 setTimeout/setInterval/performance.now，所以时钟完全由用例推。
function createClock() {
  let time = 0;
  let seq = 0;
  const timers = new Map();
  return {
    now: () => time,
    pending: () => timers.size,
    setTimeout(fn, ms) {
      const id = ++seq;
      timers.set(id, { at: time + Math.max(0, ms || 0), fn, every: 0 });
      return id;
    },
    setInterval(fn, ms) {
      const id = ++seq;
      const step = Math.max(1, ms || 1);
      timers.set(id, { at: time + step, fn, every: step });
      return id;
    },
    clear(id) { timers.delete(id); },
    async advance(ms) {
      const target = time + ms;
      for (;;) {
        let pick = null;
        for (const [id, timer] of timers) {
          if (timer.at > target) continue;
          if (!pick || timer.at < pick[1].at || (timer.at === pick[1].at && id < pick[0])) pick = [id, timer];
        }
        if (!pick) break;
        const [id, timer] = pick;
        time = Math.max(time, timer.at);
        if (timer.every) timer.at = time + timer.every;
        else timers.delete(id);
        timer.fn();
        await settle();
      }
      time = target;
      await settle();
    },
  };
}

class FakeImageData {
  constructor(data, width, height) {
    if (!data || typeof data.length !== 'number' || data.BYTES_PER_ELEMENT !== 1) {
      throw new Error('ImageData 需要 Uint8ClampedArray');
    }
    if (data.length !== width * height * 4) throw new Error('ImageData 尺寸不符');
    this.data = data;
    this.width = width;
    this.height = height;
  }
}

class FakeEvent {
  constructor(type) { this.type = type; }
}

function setup(options = {}) {
  const clock = createClock();
  const log = {
    requests: [], paints: [], buffers: [], starts: [], sources: [], tracks: [], bitmaps: [],
    captureFps: 0, audioClosed: 0, audioResumed: 0, audioOptions: null,
    mediaDevices: [], maxInFrame: 0, maxInAudio: 0,
  };
  const listeners = new Map();
  const windowObj = {
    addEventListener(name, fn) {
      if (!listeners.has(name)) listeners.set(name, []);
      listeners.get(name).push(fn);
    },
    removeEventListener(name, fn) {
      const list = listeners.get(name) || [];
      const index = list.indexOf(fn);
      if (index >= 0) list.splice(index, 1);
    },
    dispatch(name) { for (const fn of [...(listeners.get(name) || [])]) fn({ type: name }); },
    listenerCount: (name) => (listeners.get(name) || []).length,
  };
  windowObj.window = windowObj;

  const makeTrack = (kind) => {
    const handlers = new Map();
    const track = {
      kind,
      readyState: 'live',
      stopped: 0,
      endedEvents: 0,
      addEventListener(name, fn) {
        if (!handlers.has(name)) handlers.set(name, []);
        handlers.get(name).push(fn);
      },
      removeEventListener(name, fn) {
        const list = handlers.get(name) || [];
        const index = list.indexOf(fn);
        if (index >= 0) list.splice(index, 1);
      },
      dispatchEvent(event) {
        if (event && event.type === 'ended') track.endedEvents += 1;
        for (const fn of [...(handlers.get(event && event.type) || [])]) fn(event);
        return true;
      },
      stop() { track.stopped += 1; track.readyState = 'ended'; },
    };
    log.tracks.push(track);
    return track;
  };

  const makeStream = (tracks = []) => {
    const list = [...tracks];
    return {
      getTracks: () => [...list],
      getVideoTracks: () => list.filter((track) => track.kind === 'video'),
      getAudioTracks: () => list.filter((track) => track.kind === 'audio'),
      addTrack: (track) => { list.push(track); return track; },
      removeTrack: (track) => { const index = list.indexOf(track); if (index >= 0) list.splice(index, 1); },
    };
  };

  const canvas = {
    width: 0,
    height: 0,
    getContext(kind) {
      assert.equal(kind, '2d');
      return {
        drawImage(image, x, y) {
          assert.equal(x, 0);
          assert.equal(y, 0);
          log.paints.push({ width: image.width, height: image.height, bytes: image.bytes });
        },
      };
    },
    captureStream(fps) {
      log.captureFps = fps;
      const track = makeTrack('video');
      log.videoTrack = track;
      return makeStream([track]);
    },
  };

  const audio = options.withAudioContext === false ? null : {
    state: 'suspended',
    get currentTime() { return clock.now() / 1000; },
    async resume() { log.audioResumed += 1; audio.state = 'running'; },
    async close() { log.audioClosed += 1; audio.state = 'closed'; },
    createBuffer(channels, frames, rate) {
      log.buffers.push({ channels, frames, rate });
      const data = Array.from({ length: channels }, () => new Float64Array(frames));
      return { numberOfChannels: channels, length: frames, sampleRate: rate, _data: data, getChannelData: (index) => data[index] };
    },
    createBufferSource() {
      const source = {
        buffer: null,
        connected: null,
        starts: [],
        disconnected: 0,
        onended: null,
        connect(node) { source.connected = node; },
        disconnect() { source.disconnected += 1; },
        start(at) { source.starts.push(at); log.starts.push(at); },
      };
      log.sources.push(source);
      return source;
    },
    createMediaStreamDestination() {
      const track = makeTrack('audio');
      log.audioTrack = track;
      log.audioDest = { stream: makeStream([track]) };
      return log.audioDest;
    },
  };

  const frameHandler = options.frame || ((index) => (index === 0 ? frameResponse() : stillResponse()));
  const audioHandler = options.audio || (() => audioResponse());

  let inFrame = 0;
  let inAudio = 0;
  const guard = (init) => new Promise((resolve, reject) => {
    const signal = init && init.signal;
    if (!signal) return;
    if (signal.aborted) reject(abortError());
    else signal.addEventListener('abort', () => reject(abortError()), { once: true });
  });

  const fetchImpl = async (url, init = {}) => {
    const index = log.requests.filter((item) => item.url === url).length;
    log.requests.push({ url, cache: init.cache, at: clock.now() });
    if (init.signal && init.signal.aborted) throw abortError();
    if (url === FRAME_URL) {
      inFrame += 1;
      log.maxInFrame = Math.max(log.maxInFrame, inFrame);
      try { return await Promise.race([frameHandler(index), guard(init)]); } finally { inFrame -= 1; }
    }
    if (url === AUDIO_URL) {
      inAudio += 1;
      log.maxInAudio = Math.max(log.maxInAudio, inAudio);
      try { return await Promise.race([audioHandler(index), guard(init)]); } finally { inAudio -= 1; }
    }
    throw new Error('未知路由：' + url);
  };

  const context = {
    window: windowObj,
    document: { createElement(name) { assert.equal(name, 'canvas'); return canvas; } },
    fetch: fetchImpl,
    setTimeout: clock.setTimeout,
    clearTimeout: clock.clear,
    setInterval: clock.setInterval,
    clearInterval: clock.clear,
    performance: { now: () => clock.now() },
    createImageBitmap: async (blob) => {
      const bitmap = {
        width: SIZE.width, height: SIZE.height, bytes: blob && blob.size, closed: 0,
        close() { bitmap.closed += 1; },
      };
      log.bitmaps.push(bitmap);
      return bitmap;
    },
    ImageData: FakeImageData,
    Event: FakeEvent,
    MediaStream: function MediaStream(tracks) { return makeStream(tracks || []); },
    AbortController,
    navigator: {
      mediaDevices: {
        getDisplayMedia() { log.mediaDevices.push('getDisplayMedia'); throw new Error('不该走 getDisplayMedia'); },
        getUserMedia() { log.mediaDevices.push('getUserMedia'); throw new Error('不该走 getUserMedia'); },
      },
    },
    console,
  };
  if (audio) windowObj.AudioContext = function AudioContext(options) { log.audioOptions = options; return audio; };

  vm.runInNewContext(preload, context);

  const call = (overrides = {}) => windowObj.openNativeVideoRegion({
    nativeRegion: TOKEN,
    selection: { width: SIZE.width, height: SIZE.height },
    plan: {},
    ...overrides,
  });

  // 推时钟直到 promise 落地：首帧/首包超时这类用例要靠它推进。
  const drive = async (promise, step = 33, limit = 400) => {
    let settled = null;
    promise.then((value) => { settled = { value }; }, (error) => { settled = { error }; });
    for (let i = 0; i < limit && !settled; i += 1) await clock.advance(step);
    return settled;
  };

  return { window: windowObj, clock, log, call, drive, canvas };
}

test('加载本身不取帧，只装一个入口', () => {
  const h = setup();
  assert.equal(typeof h.window.openNativeVideoRegion, 'function');
  assert.equal(h.log.requests.length, 0);
  assert.equal(h.clock.pending(), 0);
});

test('凭据或尺寸不合法时直接拒绝，一个请求都不发', async () => {
  const h = setup();
  await assert.rejects(h.call({ nativeRegion: 'bad/token' }), /凭证/);
  await assert.rejects(h.call({ nativeRegion: '' }), /凭证/);
  await assert.rejects(h.call({ selection: { width: 0, height: 6 } }), /尺寸/);
  await assert.rejects(h.call({ selection: { width: 8.5, height: 6 } }), /尺寸/);
  await assert.rejects(h.call({ selection: null }), /尺寸/);
  assert.equal(h.log.requests.length, 0);
  assert.equal(h.log.tracks.length, 0);
});

test('调用后才开始：视频轨 30fps，首帧画上才返回；204 期间继续按帧重画', async () => {
  const h = setup();
  const session = await h.call();

  assert.equal(h.log.captureFps, 30);
  assert.equal(typeof session.close, 'function');
  assert.equal(session.stream.getVideoTracks()[0], h.log.videoTrack);
  assert.equal(session.stream.getAudioTracks().length, 0, '没要系统声就没有音轨');
  assert.deepEqual(h.log.paints[0], { width: 8, height: 6, bytes: FRAME_SIZE });
  assert.equal(h.log.requests[0].url, FRAME_URL);
  assert.equal(h.log.requests[0].cache, 'no-store');
  assert.equal(h.log.requests.some((item) => item.url === AUDIO_URL), false, '不要声音就不碰 /audio');

  const beforeRequests = h.log.requests.length;
  const beforePaints = h.log.paints.length;
  await h.clock.advance(330);
  assert.ok(h.log.requests.length - beforeRequests >= 5, '仍在按节奏取帧');
  assert.ok(h.log.paints.length - beforePaints >= 5, '204 静帧也要重画，视频轨才不断流');
  assert.equal(h.log.maxInFrame, 1, '取帧串行，不并发');
  assert.equal(h.log.mediaDevices.length, 0, '不碰任何设备采集');

  session.close();
  assert.equal(h.log.videoTrack.stopped, 1);
});

test('取帧返回 200 但帧大小不对（空或超过原像素字节数）：直接失败，不拿半截画面上屏', async () => {
  for (const bad of [0, FRAME_BYTES + 1]) {
    const h = setup({ frame: () => frameResponse(200, bad) });
    const outcome = await h.drive(h.call());
    assert.ok(outcome.error, '必须失败');
    assert.match(outcome.error.message, /帧大小/);
    assert.equal(h.log.paints.length, 0);
    assert.equal(h.log.videoTrack.stopped, 1);
  }
});

test('取帧 HTTP 非成功：报错并清理，不假成功', async () => {
  const h = setup({ frame: () => frameResponse(500, 0) });
  const outcome = await h.drive(h.call());
  assert.match(outcome.error.message, /500/);
  assert.equal(h.log.paints.length, 0);
  assert.equal(h.log.videoTrack.stopped, 1);
  assert.equal(h.clock.pending(), 0, '不留定时器');
});

test('一直是 204（没有首帧）：等到上限就失败，之后不再取帧', async () => {
  const h = setup({ frame: () => stillResponse() });
  const outcome = await h.drive(h.call());
  assert.match(outcome.error.message, /首帧/);
  assert.equal(h.log.paints.length, 0);
  assert.equal(h.log.videoTrack.stopped, 1);
  const count = h.log.requests.length;
  await h.clock.advance(2000);
  assert.equal(h.log.requests.length, count, '失败后不再取帧');
  assert.equal(h.clock.pending(), 0);
});

test('开录后取帧中断：轨道派发 ended 通知录像页，并停掉全部', async () => {
  let broken = false;
  const h = setup({
    frame: (index) => {
      if (broken) return frameResponse(500, 0);
      return index === 0 ? frameResponse() : stillResponse();
    },
  });
  const session = await h.call();
  const ended = [];
  h.log.videoTrack.addEventListener('ended', () => ended.push('video'));

  broken = true;
  await h.clock.advance(200);
  assert.deepEqual(ended, ['video'], '录像页靠这根轨道认「采集被收回」');
  assert.ok(h.log.videoTrack.stopped >= 1);
  const count = h.log.requests.length;
  await h.clock.advance(1000);
  assert.equal(h.log.requests.length, count, '断了就不再取帧');
  assert.equal(h.clock.pending(), 0);
  session.close();
  assert.equal(ended.length, 1, '关闭不能重复派发');
});

test('wantSystem：先要到首包才开录，音轨按 48kHz 双声道交错 PCM 排期', async () => {
  const h = setup({ audio: () => audioResponse(25) });
  const session = await h.call({ plan: { wantSystem: true } });

  assert.equal(h.log.audioOptions.sampleRate, AUDIO_RATE, '按 48kHz 建 AudioContext');
  assert.equal(h.log.audioResumed, 1);
  const audioTrack = session.stream.getAudioTracks()[0];
  assert.equal(audioTrack, h.log.audioTrack, '音轨来自 MediaStreamDestination');
  assert.equal(h.log.buffers.length, 1, '开始前就备好首包');
  const packet = h.log.buffers[0];
  assert.deepEqual(packet, { channels: 2, frames: 1200, rate: AUDIO_RATE });
  const source = h.log.sources[0];
  assert.equal(source.connected, h.log.audioDest, '接到 destination 上');
  assert.ok(source.starts[0] >= 0.05, '排到将来，不追着 currentTime');
  assert.ok(Math.abs(source.buffer._data[0][0] - 1000 / 32768) < 1e-9, '左声道按小端解');
  assert.ok(Math.abs(source.buffer._data[1][0] + 1000 / 32768) < 1e-9, '右声道按交错偏移解');
  assert.equal(h.log.mediaDevices.length, 0, '麦克风归外部，这里不碰');

  // 时钟往前走，声音继续被要、继续往后排。
  await h.clock.advance(120);
  assert.ok(h.log.buffers.length >= 2, '声音包持续补进来');
  assert.ok(h.log.starts[1] > h.log.starts[0], '排期单调递增');
  assert.equal(h.log.maxInAudio, 1, '取声串行');
  assert.equal(h.log.maxInFrame, 1, '取帧串行');
  assert.equal(h.log.requests.some((item) => item.url === FRAME_URL), true, '画面与声音平行');
  assert.equal(h.log.requests.some((item) => item.url === AUDIO_URL), true);

  session.close();
  assert.equal(h.log.audioTrack.stopped, 1);
  assert.equal(h.log.audioClosed, 1, '关闭时 AudioContext 也收掉');
});

test('wantSystem 但首包一直不来：明确失败，不悄悄录成无声', async () => {
  const h = setup({ audio: () => stillResponse() });
  const outcome = await h.drive(h.call({ plan: { wantSystem: true } }));
  assert.match(outcome.error.message, /声音/);
  assert.ok(outcome.error.message.length > 0);
  assert.equal(h.log.audioTrack.stopped, 1);
  assert.equal(h.log.videoTrack.stopped, 1);
  assert.equal(h.log.audioClosed, 1);
  assert.equal(h.clock.pending(), 0);
});

test('声音包长度不对：失败并清理，不把半包塞进音轨', async () => {
  const h = setup({ audio: () => ({ status: 200, async arrayBuffer() { return bufferOf(3, 1); } }) });
  const outcome = await h.drive(h.call({ plan: { wantSystem: true } }));
  assert.match(outcome.error.message, /声音包长度/);
  assert.equal(h.log.buffers.length, 0);
  assert.equal(h.log.videoTrack.stopped, 1);
});

test('close 幂等：停完不再取帧、不派发 ended、监听也摘掉', async () => {
  const h = setup();
  const session = await h.call();
  session.close();
  session.close();
  assert.equal(h.log.videoTrack.stopped, 1, '重复关闭不重复停轨');
  assert.equal(h.log.videoTrack.endedEvents, 0, '正常关闭不是错误');
  assert.equal(h.window.listenerCount('pagehide'), 0);
  const count = h.log.requests.length;
  await h.clock.advance(500);
  assert.equal(h.log.requests.length, count);
  assert.equal(h.clock.pending(), 0);
});

test('pagehide 静默停止，跟 close 一样不惊动录像页', async () => {
  const h = setup({ audio: () => audioResponse() });
  const session = await h.call({ plan: { wantSystem: true } });
  h.window.dispatch('pagehide');
  assert.equal(h.log.videoTrack.stopped, 1);
  assert.equal(h.log.audioTrack.stopped, 1);
  assert.equal(h.log.audioClosed, 1);
  assert.equal(h.log.videoTrack.endedEvents, 0);
  assert.equal(h.log.audioTrack.endedEvents, 0);
  const count = h.log.requests.length;
  await h.clock.advance(500);
  assert.equal(h.log.requests.length, count, '停了就不再要帧');
  assert.equal(h.clock.pending(), 0);
  session.close();
});

test('关闭时挂着的取帧被放弃，不会在停止后继续占请求', async () => {
  let hang = false;
  const h = setup({
    frame: (index) => {
      if (hang) return new Promise(() => {});
      return index === 0 ? frameResponse() : stillResponse();
    },
  });
  const session = await h.call();
  hang = true;
  await h.clock.advance(66);
  session.close();
  await settle();
  const count = h.log.requests.length;
  await h.clock.advance(500);
  assert.equal(h.log.requests.length, count);
  assert.equal(h.clock.pending(), 0);
});
