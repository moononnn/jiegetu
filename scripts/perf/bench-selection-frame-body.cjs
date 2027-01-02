'use strict';
// 选区冻结帧响应体读取（renderer/selection.js readFrameBody）优化前后对照。
// 同一输入交替跑（每轮换先后，避免顺序/GC 偏置）：
//   legacy = HEAD 版本（parts 收集所有块 → 末尾一次性整帧拷贝）
//   next   = 新实现核心（按预期字节数定长数组直填；首块整帧且底层精确时直取原 ArrayBuffer）
// 量每次耗时与函数新增 ArrayBuffer 字节（--expose-gc 后 arrayBuffers 差值）。
// 注意：多块场景两边都仍要逐块拷一次，耗时与新增分配应当持平；
// 收益只在首块整帧路径（零拷贝、0 新增分配）。
// 运行：node --expose-gc scripts/perf/bench-selection-frame-body.cjs
const { performance } = require('node:perf_hooks');

const FRAME_4K = 3840 * 2160 * 4;
const RUNS = Number(process.env.BENCH_RUNS || 11);
const gc = typeof global.gc === 'function' ? global.gc : () => {};

async function readFrameBodyLegacy(response, timing, startedAt, now) {
  const reader = response.body?.getReader?.();
  if (!reader) return response.arrayBuffer();
  const parts = [];
  let length = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    if (parts.length === 0) timing.firstChunkMs = Math.round(now() - startedAt);
    parts.push(value);
    length += value.length;
  }
  timing.chunks = parts.length;
  timing.lastChunkMs = Math.round(now() - startedAt);
  const out = new Uint8Array(length);
  let offset = 0;
  for (const part of parts) { out.set(part, offset); offset += part.length; }
  return out.buffer;
}

async function readFrameBodyNext(response, timing, startedAt, now, expectedBytes) {
  const reader = response.body?.getReader?.();
  if (!reader) return response.arrayBuffer();
  if (!Number.isInteger(expectedBytes) || expectedBytes <= 0) throw new Error('冻结帧尺寸无效');
  let out = null;
  let direct = null;
  let offset = 0;
  let chunks = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    if (chunks === 0) timing.firstChunkMs = Math.round(now() - startedAt);
    chunks += 1;
    if (value.length === 0) continue;
    if (value.length > expectedBytes - offset) throw new Error('冻结帧数据不完整');
    if (offset === 0 && value.length === expectedBytes) {
      if (value.byteOffset === 0 && value.buffer && value.buffer.byteLength === expectedBytes) direct = value.buffer;
      else { out = new Uint8Array(expectedBytes); out.set(value, 0); }
    } else {
      if (!out) out = new Uint8Array(expectedBytes);
      out.set(value, offset);
    }
    offset += value.length;
  }
  timing.chunks = chunks;
  timing.lastChunkMs = Math.round(now() - startedAt);
  if (offset !== expectedBytes) throw new Error('冻结帧数据不完整');
  return direct || out.buffer;
}

function checksum(buffer) {
  const view = new Uint8Array(buffer);
  let sum = 0;
  for (let i = 0; i < view.length; i += 1) sum = (sum + view[i] * (i % 251 + 1)) % 0xffffffff;
  return `${view.length}:${sum}`;
}

function splitIntoViews(source, chunkCount) {
  const views = [];
  const step = Math.ceil(source.length / chunkCount);
  for (let at = 0; at < source.length; at += step) views.push(source.subarray(at, Math.min(source.length, at + step)));
  return views;
}

function responseFrom(views) {
  return { ok: true, body: { getReader: () => { let i = 0; return {
    read: async () => (i < views.length ? { done: false, value: views[i++] } : { done: true })
  }; } } };
}

async function bench(label, chunkCount, expected) {
  const source = new Uint8Array(expected);
  for (let i = 0; i < source.length; i += 1) source[i] = (i * 31 + 7) & 255;
  const views = splitIntoViews(source, chunkCount);
  const impls = { legacy: [readFrameBodyLegacy, false], next: [readFrameBodyNext, true] };
  const samples = { legacy: [], next: [] };
  const digest = {};
  let keep = null;

  const sample = async name => {
    const [impl, withExpected] = impls[name];
    const timing = {};
    const now = () => performance.now();
    gc();
    const before = process.memoryUsage().arrayBuffers;
    const started = performance.now();
    const buffer = withExpected
      ? await impl(responseFrom(views), timing, now(), now, expected)
      : await impl(responseFrom(views), timing, now(), now);
    const elapsed = performance.now() - started;
    const allocated = process.memoryUsage().arrayBuffers - before;
    samples[name].push({ elapsed, allocated });
    digest[name] = { sum: checksum(buffer), direct: buffer === (views.length === 1 ? views[0].buffer : null) };
    keep = buffer;
    return keep;
  };

  for (let w = 0; w < 2; w += 1) { await sample('legacy'); await sample('next'); }
  samples.legacy.length = 0; samples.next.length = 0;
  for (let r = 0; r < RUNS; r += 1) {
    if (r % 2 === 0) { await sample('legacy'); await sample('next'); }
    else { await sample('next'); await sample('legacy'); }
  }
  if (digest.legacy.sum !== digest.next.sum) throw new Error(`${label} 输出不一致`);
  const summarize = rows => {
    const times = rows.map(row => row.elapsed).sort((a, b) => a - b);
    const allocs = rows.map(row => row.allocated).sort((a, b) => a - b);
    return {
      medianMs: Number(times[Math.floor(times.length / 2)].toFixed(2)),
      minMs: Number(times[0].toFixed(2)),
      maxMs: Number(times[times.length - 1].toFixed(2)),
      allocatedBytes: allocs[Math.floor(allocs.length / 2)]
    };
  };
  return { label, chunks: views.length, bytes: expected, legacy: summarize(samples.legacy), next: summarize(samples.next), digest };
}

(async () => {
  const results = [];
  results.push(await bench('4K 单块整帧', 1, FRAME_4K));
  results.push(await bench('4K 8 块', 8, FRAME_4K));
  results.push(await bench('4K 64KB 小块', Math.ceil(FRAME_4K / (64 * 1024)), FRAME_4K));
  results.push(await bench('1080p 单块整帧', 1, 1920 * 1080 * 4));
  for (const row of results) {
    console.log(`${row.label} (${row.bytes} B, ${row.chunks} 块)`);
    console.log(`  legacy: ${row.legacy.medianMs} ms/op (${row.legacy.minMs}–${row.legacy.maxMs})，新增 ArrayBuffer ${row.legacy.allocatedBytes} B，direct=${row.digest.legacy.direct}`);
    console.log(`  next  : ${row.next.medianMs} ms/op (${row.next.minMs}–${row.next.maxMs})，新增 ArrayBuffer ${row.next.allocatedBytes} B，direct=${row.digest.next.direct}`);
    console.log(`  输出校验和一致：${row.digest.legacy.sum}`);
  }
})();
