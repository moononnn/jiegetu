'use strict';
// GIF 编码 worker：只接收「当前画面」的 RGBA 帧并编码，不采屏、不碰窗口、不打日志。
// 宿主的校验不算数：init、每帧长度、时间单调都在这里独立再验一遍。
// 编码用 gifenc（MIT）：首帧写 GIF89a/LSD/GCT/NETSCAPE(repeat=0)，之后每个变化帧自带局部调色板，
// 都是整幅不透明帧，所以处置方式固定为 1（do not dispose），不会出现透明泄漏或半幅擦除。
const { parentPort } = require('node:worker_threads');
const { GIFEncoder, quantize, applyPalette } = require('gifenc');

const MAX_EDGE = 4096;
const MAX_PIXELS = 4_000_000;
const FRAME_LIMIT_MS = 30000;
const FINISH_LIMIT_MS = 31000;
// GIF 延迟单位是 1/100 秒；0 会被浏览器当成 100ms，反而更慢，所以最小时长按 1 厘秒写。
const MIN_DELAY_CS = 1;

function coded(code, message) { return Object.assign(new Error(message), { code }); }

let config = null;      // { width, height, maxBytes, rounded }
let encoder = null;     // gifenc GIFEncoder
let held = null;        // 还没写出的那一帧 { index, palette, transparentIndex, elapsedMs }
let writtenCs = 0;      // 已经写进 GCE 的总时长（厘秒），用于累计误差校正
let lastElapsed = 0;
let finished = false;
// 圆角：宽高固定，遮罩只算一次；cutPositions 是四角要切掉的像素下标（颜色索引数组里的位置）。
let cutPositions = null;

// 与 core/rounded-screenshot.cjs 同一套：半径 = min(24, 短边/30)，每像素 16 个子点。
// GIF 只能一位透明，覆盖率过半就保留、不足就切掉，边缘会有细阶梯度，跟原图圆角一个形状。
function buildCornerMask(width, height) {
  const radius = Math.min(24, Math.min(width, height) / 30);
  if (!(radius > 0)) return [];
  const radiusSquared = radius * radius;
  const edge = Math.min(Math.ceil(radius), Math.ceil(Math.min(width, height) / 2));
  const cut = [];
  for (let y = 0; y < edge; y += 1) {
    for (let x = 0; x < edge; x += 1) {
      let hits = 0;
      for (let sy = 0; sy < 4; sy += 1) {
        for (let sx = 0; sx < 4; sx += 1) {
          const dx = Math.max(0, radius - x - (sx + 0.5) / 4);
          const dy = Math.max(0, radius - y - (sy + 0.5) / 4);
          if (dx * dx + dy * dy <= radiusSquared) hits += 1;
        }
      }
      if (hits >= 8) continue;
      for (const row of y === height - 1 - y ? [y] : [y, height - 1 - y]) {
        for (const col of x === width - 1 - x ? [x] : [x, width - 1 - x]) {
          cut.push(row * width + col);
        }
      }
    }
  }
  return cut;
}

function readConfig(message) {
  const width = message?.width, height = message?.height, maxBytes = message?.maxBytes;
  if (!Number.isSafeInteger(width) || !Number.isSafeInteger(height) || width < 1 || height < 1 ||
      width > MAX_EDGE || height > MAX_EDGE || width * height > MAX_PIXELS) {
    throw coded('BAD_SIZE', `GIF 尺寸无效：宽高须为 1..${MAX_EDGE} 的安全整数，且总像素不超过 ${MAX_PIXELS}`);
  }
  if (!Number.isSafeInteger(maxBytes) || maxBytes < 1) throw coded('BAD_MAX_BYTES', 'maxBytes 必须是正整数');
  return { width, height, maxBytes, rounded: message?.rounded === true };
}

function checkElapsed(value, limit) {
  if (typeof value !== 'number' || !Number.isFinite(value)) throw coded('BAD_ELAPSED', '帧时间必须是有限数值');
  if (value < 0 || value > limit) throw coded('BAD_ELAPSED', `帧时间须在 0..${limit}ms 之间`);
  if (value < lastElapsed) throw coded('TIME_BACKWARDS', '帧时间不能回退');
  return value;
}

// 目标时刻的绝对厘秒数减去已写总量：每帧都按「墙钟总量」校正，舍入误差不会累积成加速/减速。
function delayCsUntil(elapsedMs) {
  return Math.max(MIN_DELAY_CS, Math.round(elapsedMs / 10) - writtenCs);
}

function checkBytes() {
  const size = encoder.bytesView().byteLength;
  if (size > config.maxBytes) {
    throw coded('MAX_BYTES', `GIF 已经 ${size} 字节，超过 ${config.maxBytes} 字节上限`);
  }
}

// 把手上这一帧按「到 specElapsed 为止的停留时长」写出（gifenc 的 delay 参数是毫秒）。
function writeHeld(specElapsed) {
  const delayCs = delayCsUntil(specElapsed);
  encoder.writeFrame(held.index, config.width, config.height, {
    palette: held.palette, delay: delayCs * 10, repeat: 0,
    transparent: held.transparentIndex >= 0, transparentIndex: held.transparentIndex,
    dispose: 1, colorDepth: 8,
  });
  writtenCs += delayCs;
  checkBytes();
}

function handleFrame(id, message) {
  const elapsed = checkElapsed(message.elapsedMs, FRAME_LIMIT_MS);
  if (finished) throw coded('FINISHED', 'GIF 已经结束，不能再加帧');
  const expected = config.width * config.height * 4;
  if (!(message.buffer instanceof ArrayBuffer) || message.buffer.byteLength !== expected) {
    throw coded('BAD_FRAME', `帧数据必须是 ${expected} 字节的 RGBA（ArrayBuffer）`);
  }
  const rgba = new Uint8Array(message.buffer);
  // 带圆角时留一个调色板槽给透明色：多出来的那一格只给四角用，不参与量化。
  const palette = quantize(rgba, config.rounded ? 255 : 256, { format: 'rgb565' });
  const index = applyPalette(rgba, palette, 'rgb565');
  let frameTransparentIndex = -1;
  if (config.rounded && cutPositions && cutPositions.length) {
    // 哨兵色只占槽位，永远不会显示；把四角像素的索引改成它就算切掉。
    palette.push([0, 0, 0]);
    frameTransparentIndex = palette.length - 1;
    for (const position of cutPositions) {
      if (position < index.length) index[position] = frameTransparentIndex;
    }
  }
  // 先按新帧到达的时刻把上一帧的停留时长写进去，再换上新帧。
  if (held) writeHeld(elapsed);
  held = { index, palette, transparentIndex: frameTransparentIndex, elapsedMs: elapsed };
  lastElapsed = elapsed;
  parentPort.postMessage({ type: 'ok', id });
}

function handleFinish(id, message) {
  const elapsed = checkElapsed(message.elapsedMs, FINISH_LIMIT_MS);
  if (finished) throw coded('FINISHED', 'GIF 已经结束过了');
  if (!held) throw coded('NO_FRAMES', '还没有可写出的帧');
  writeHeld(elapsed);
  encoder.finish();
  checkBytes();
  finished = true;
  const view = encoder.bytesView();
  const copy = view.slice(); // 独立缓冲，便于 transfer 给宿主
  parentPort.postMessage({ type: 'done', id, buffer: copy.buffer, bytes: copy.byteLength }, [copy.buffer]);
  held = null;
}

parentPort.on('message', message => {
  if (!message || typeof message !== 'object') return;
  const id = Number.isSafeInteger(message.id) ? message.id : null;
  try {
    if (message.type === 'init') {
      if (config) throw coded('ALREADY_INIT', '已经初始化过了');
      config = readConfig(message);
      encoder = GIFEncoder();
      // 圆角遮罩与宽高绑定，只在这里算一次；帧里只改索引，不重复算覆盖率。
      cutPositions = config.rounded ? buildCornerMask(config.width, config.height) : null;
      parentPort.postMessage({ type: 'ready', id });
      return;
    }
    if (!config || !encoder) throw coded('NOT_READY', 'GIF 编码器还没初始化');
    if (message.type === 'frame') handleFrame(id, message);
    else if (message.type === 'finish') handleFinish(id, message);
    else throw coded('BAD_MESSAGE', '未知指令');
  } catch (error) {
    parentPort.postMessage({ type: 'error', id, code: error?.code || 'ENCODE_FAILED',
      message: error?.message || 'GIF 编码失败' });
  }
});
