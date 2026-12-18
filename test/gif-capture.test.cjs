'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const { EventEmitter } = require('node:events');
const { spawnSync } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');
const { createWinCapture } = require('../main/win-capture.cjs');

// Synthetic pipes only: never start a desktop capture in these tests.
test('GIF purpose explicitly selects the recording helper without affecting snapshot/scroll', () => {
  for (const [purpose, suffix] of [['record', ['--record']], ['snapshot', ['--snapshot']], ['scroll', []]]) {
    const child = new EventEmitter();
    child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.stdin = new EventEmitter();
    child.stdin.end = () => {}; child.kill = () => {};
    let args, invokedExecutable;
    const source = createWinCapture({ x: -20, y: 5, width: 2, height: 2 }, {
      purpose, spawn: (exe, values) => { invokedExecutable = exe; args = values; return child; }
    });
    assert.deepEqual(args, ['-20', '5', '2', '2', ...suffix]);
    assert.equal(path.basename(invokedExecutable), purpose === 'record' ? 'wgc-record.exe' : 'wgc-capture.exe');
    source.stop();
  }
});

test('GIF capture rejects oversized frames and lazy start before spawning', () => {
  const never = () => { throw new Error('must not spawn'); };
  for (const [width, height] of [[2001, 2000], [4097, 1], [1, 4097]]) {
    assert.throws(() => createWinCapture({ x: 0, y: 0, width, height }, { purpose: 'record', spawn: never }), /采集范围/);
  }
  assert.throws(() => createWinCapture({ x: 0, y: 0, width: 2, height: 2 }, {
    purpose: 'record', deferredStart: true, spawn: never
  }), /只有普通快照/);
});

const executable = path.join(__dirname, '../native/wgc-record.exe');
test('录制也不向 WGC 要指针：契约留在源码里，帧里的指针由本进程自己画', () => {
  const source = fs.readFileSync(path.join(__dirname, '../native/wgc-capture.cs'), 'utf8');
  assert.match(source, /session\.IsCursorCaptureEnabled=false/);
  assert.doesNotMatch(source, /IsCursorCaptureEnabled=recording/);
  assert.match(source, /painter\.Track\(\)/);
  assert.match(source, /painter\.Compose\(rgba,width,height,x,y\)/);
  assert.match(source, /painter\.Dispose\(\)/);
  // 8ms 采样线程和主线程 Track 必须读同一套物理指针坐标：采样线程默认没有 DPI 感知，
  // 200% 缩放下它按逻辑像素折半，两套坐标混进同一条轨迹，光带就退化成一笔固定的斜线。
  const samplerHead = source.slice(source.indexOf('void SampleLoop()'), source.indexOf('while (!samplerStop)'));
  assert.match(samplerHead, /SetThreadDpiAwarenessContext\(new IntPtr\(-4\)\)/);
  assert.match(source, /GetPhysicalCursorPos\(out p\)/);
  assert.match(source, /if \(!GetPhysicalCursorPos\(out actual\) && !GetCursorPos\(out actual\)\) actual=info\.Position;/);
});
test('built native recorder accepts --record but rejects excess geometry before allocating/capturing', {
  skip: process.platform !== 'win32' || !fs.existsSync(executable)
}, () => {
  for (const [width, height] of [[2001, 2000], [4097, 1], [1, 4097]]) {
    const result = spawnSync(executable, ['0', '0', String(width), String(height), '--record'], {
      windowsHide: true, timeout: 10000, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe']
    });
    assert.equal(result.status, 1, result.stderr);
    assert.match(result.stderr, /invalid-region/);
    assert.doesNotMatch(result.stderr, /invalid-arguments/);
    assert.equal(result.stdout, '');
  }
});
