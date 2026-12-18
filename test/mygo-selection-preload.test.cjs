const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const preload = fs.readFileSync(path.join(__dirname, '../goapp/webselection.js'), 'utf8');
function bridgeHarness(requestAnimationFrame, result = true) {
  const calls = [];
  const window = { innerWidth: 1536, innerHeight: 864, mygo: {
    call: (...args) => { calls.push(JSON.parse(JSON.stringify(args))); return result; },
  } };
  vm.runInNewContext(preload, {
    window, requestAnimationFrame, setTimeout, clearTimeout,
    performance: { now: () => 12.345 },
  });
  const preloadCalls = calls.splice(0);
  return { page: window.selection, calls, preloadCalls };
}

test('preload reports only its start timing without waiting or touching the page API', () => {
  const { page, calls, preloadCalls } = bridgeHarness(() => {});
  assert.equal(typeof page.init, 'function');
  assert.equal(preloadCalls.length, 1);
  assert.deepEqual(preloadCalls[0], ['selection.Diagnostic', 'selection-preload-start', { performanceNowMs: 12.3 }]);
  assert.equal(calls.length, 0);
});

test('MyGo rounds render rectangles while leaving the shared renderer contract intact', () => {
  const { page, calls } = bridgeHarness(() => {});
  const rect = { x: 10.4, y: 20.8, width: 400.8, height: 200.2 };
  const wire = { x: 10, y: 21, width: 401, height: 200 };
  page.beginVideo({ rect });
  page.beginRecord(rect, true);
  page.beginScroll(rect);
  page.editSource(rect);
  page.commit(rect, 'copy');
  assert.deepEqual(calls, [
    ['selection.BeginVideo', wire, 1536, 864],
    ['selection.BeginRecord', wire, true, 1536, 864],
    ['selection.BeginScroll', wire, 1536, 864],
    ['selection.EditSource', wire, '', '', 1536, 864],
    ['selection.Commit', wire, 'copy', '', false, 1536, 864],
  ]);
  assert.equal(rect.x, 10.4);
});

test('rejecting no-bar capture restores the shared page selection', async () => {
  const { page } = bridgeHarness(() => {}, false);
  const result = await page.beginScroll({ x: 1, y: 2, width: 300, height: 500 });
  assert.equal(result.canceled, true);
  assert.equal(result.started, undefined);
});

test('a hidden WebView with no animation frames still sends Ready and then FirstFrame', async () => {
  const { page, calls } = bridgeHarness(() => {});
  await page.ready();
  assert.deepEqual(calls, [['selection.Ready'], ['selection.FirstFrame']]);
});

test('Ready false skips the shown paint wait and never reports FirstFrame', async () => {
  const { page, calls } = bridgeHarness(() => {}, false);
  const result = await page.ready();
  assert.equal(result, false);
  assert.deepEqual(calls, [['selection.Ready']]);
});

test('Ready skips the hidden paint wait and keeps the shown two-frame guard before FirstFrame', async () => {
  const calls = [];
  const timers = [];
  const frames = [];
  const window = { innerWidth: 1536, innerHeight: 864, mygo: {
    call: (...args) => { calls.push(JSON.parse(JSON.stringify(args))); return true; },
  } };
  const fakeSetTimeout = (fn, ms) => { const id = timers.length + 1; timers.push({ fn, ms }); return id; };
  const fakeClearTimeout = () => {};
  vm.runInNewContext(preload, {
    window,
    requestAnimationFrame: (fn) => { frames.push(fn); return frames.length; },
    setTimeout: fakeSetTimeout,
    clearTimeout: fakeClearTimeout,
  });
  calls.length = 0; // 忽略预载开始时的 selection-preload-start 诊断
  const pending = window.selection.ready();
  assert.deepEqual(calls, [['selection.Ready']]);
  assert.equal(timers.length, 0, '不该在隐藏态再挂 120ms 等待计时器');
  await Promise.resolve();
  assert.deepEqual(timers.map((timer) => timer.ms), [400]);
  assert.equal(frames.length, 1);
  frames.shift()();
  await Promise.resolve();
  assert.equal(frames.length, 1);
  frames.shift()();
  await pending;
  assert.deepEqual(calls, [['selection.Ready'], ['selection.FirstFrame']]);
});
