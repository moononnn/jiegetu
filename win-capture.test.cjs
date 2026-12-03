'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const { EventEmitter } = require('node:events');
const { createWinCapture } = require('../main/win-capture.cjs');
const region = { x: -20, y: 5, width: 2, height: 2 };
function packet({ sequence = 1, fresh = true, width = 2, height = 2, magic = 'JGC2', flags = fresh ? 1 : 0 } = {}) {
  const header = Buffer.alloc(20); header.write(magic); header.writeUInt32LE(width, 4); header.writeUInt32LE(height, 8);
  header.writeUInt32LE(sequence, 12); header.writeUInt32LE(flags, 16);
  return fresh ? Buffer.concat([header, Buffer.from([1,2,3,255,4,5,6,255,7,8,9,255,10,11,12,255])]) : header;
}
function harness(options = {}) {
  const child = new EventEmitter(); child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.stdin = new EventEmitter();
  child.writes = []; child.kills = 0; child.stdin.write = value => child.writes.push(value.toString());
  child.stdin.end = value => child.writes.push(value.toString()); child.kill = () => { child.kills++; };
  let called;
  const source = createWinCapture(region, { ...options, spawn: (...args) => { called = args; return child; } });
  return { source, child, called };
}
test('只用隐藏控制台的独立原生进程，无 shell，物理 ROI 不缩放', async () => {
  const h = harness(); assert.deepEqual(h.called[1], ['-20','5','2','2']);
  assert.equal(h.called[2].windowsHide, true); assert.equal(h.called[2].shell, undefined);
  const waiting = h.source.next(); assert.deepEqual(h.child.writes, ['N']); h.child.stdout.emit('data', packet());
  const image = await waiting; assert.equal(image.fresh, true); assert.equal(image.sequence, 1); assert.equal(image.data.length, 16);
  assert.deepEqual([...image.data], [1,2,3,255,4,5,6,255,7,8,9,255,10,11,12,255]); h.source.stop();
});
test('任意管道拆包均可拼成完整帧，返回像素拥有独立内存', async () => {
  const h = harness(), p = h.source.next(), bytes = packet();
  for (const byte of bytes) h.child.stdout.emit('data', Buffer.from([byte]));
  const image = await p; const next = h.source.next(); const second = packet({ sequence: 2 }); second[20] = 77;
  h.child.stdout.emit('data', second); assert.equal((await next).data[0], 77); assert.equal(image.data[0], 1); h.source.stop();
});
test('无新帧只返回标记，无缓存像素，不能冒充新帧', async () => {
  const h = harness(); let p = h.source.next(); h.child.stdout.emit('data', packet()); await p;
  p = h.source.next(); h.child.stdout.emit('data', packet({ fresh: false }));
  assert.deepEqual(await p, { fresh: false, sequence: 1, width: 2, height: 2 }); h.source.stop();
});
test('全屏新帧但选区逐字节未变时，不重复传像素给匹配队列', async () => {
  const h = harness(); let p = h.source.next(); h.child.stdout.emit('data', packet()); await p;
  for (let sequence = 2; sequence <= 20; sequence++) {
    p = h.source.next(); h.child.stdout.emit('data', packet({ sequence }));
    assert.deepEqual(await p, { fresh: false, sequence, width: 2, height: 2 });
  }
  h.source.stop();
});
test('一个通道变化也保留，改动后回到原图同样是新画面', async () => {
  const h = harness(); let p = h.source.next(); h.child.stdout.emit('data', packet()); const first = await p;
  p = h.source.next(); const second = packet({ sequence: 2 }); second[35] = 254; h.child.stdout.emit('data', second);
  const changed = await p; assert.equal(changed.fresh, true); assert.equal(changed.data[15], 254);
  p = h.source.next(); h.child.stdout.emit('data', packet({ sequence: 3 }));
  const returned = await p; assert.equal(returned.fresh, true); assert.deepEqual(returned.data, first.data); h.source.stop();
});
test('调用方不能改写去重参照，静止标记也不能清掉参照', async () => {
  const h = harness(); let p = h.source.next(); h.child.stdout.emit('data', packet()); const first = await p;
  first.data.fill(0);
  p = h.source.next(); h.child.stdout.emit('data', packet({ fresh: false })); assert.equal((await p).fresh, false);
  p = h.source.next(); h.child.stdout.emit('data', packet({ sequence: 2 })); assert.equal((await p).fresh, false); h.source.stop();
});
test('同一时刻只有一次原生采样，并发请求不会增加内存或发第二条指令', async () => {
  const h = harness(), p = h.source.next(); await assert.rejects(h.source.next(), /上一帧/);
  assert.deepEqual(h.child.writes, ['N']); h.child.stdout.emit('data', packet()); await p; h.source.stop();
});
for (const [name, options] of [['magic',{magic:'BAD!'}],['size',{width:1}],['flags',{flags:2}],['zero-sequence',{sequence:0}]]) {
  test(`非法 ${name} 立即停原生源，不猜测像素`, async () => {
    const h = harness(), p = h.source.next(); h.child.stdout.emit('data', packet(options));
    await assert.rejects(p, /帧头或顺序/); assert.equal(h.child.kills, 1); await assert.rejects(h.source.next());
  });
}
test('回退的帧序号和首次无新帧不能通过', async () => {
  for (const firstStale of [false, true]) {
    const h = harness(); let p = h.source.next();
    h.child.stdout.emit('data', packet({ fresh: !firstStale }));
    if (firstStale) await assert.rejects(p, /顺序/);
    else { await p; p = h.source.next(); h.child.stdout.emit('data', packet()); await assert.rejects(p, /顺序/); }
  }
});
test('多余像素或无新帧夹带像素都拒收', async () => {
  for (const stale of [false, true]) {
    const h = harness(); let p = h.source.next(); h.child.stdout.emit('data', packet()); await p;
    p = h.source.next(); h.child.stdout.emit('data', Buffer.concat([packet({ sequence: stale ? 1 : 2, fresh: !stale }), Buffer.from([1])]));
    await assert.rejects(p, /像素/); assert.equal(h.child.kills, 1);
  }
});
test('进程中断/半帧 EOF 不会输出不完整像素', async () => {
  const h = harness(), p = h.source.next(); h.child.stdout.emit('data', packet().subarray(0, 25));
  h.child.stderr.emit('data', Buffer.from('capture-helper:monitor-changed')); h.child.stdout.emit('end');
  await assert.rejects(p, /monitor-changed/); assert.equal(h.child.kills, 1);
});
test('取消拒绝待采样，晚到回包不再处理，重复 stop 安全', async () => {
  const h = harness(), p = h.source.next(); h.source.stop(); h.source.stop();
  h.child.stdout.emit('data', packet()); await assert.rejects(p, /已取消/); await assert.rejects(h.source.next(), /已取消/);
  assert.deepEqual(h.child.writes, ['N','Q']); h.child.emit('exit', 0);
});
test('原生采样有超时，超时后终止子进程', async () => {
  const h = harness({ timeoutMs: 10 }); await assert.rejects(h.source.next(), /超时/); assert.equal(h.child.kills, 1);
});
test('启动失败与管道错误不会悬挂 Promise', async () => {
  for (const start of [true, false]) {
    const h = harness(), p = h.source.next();
    (start ? h.child : h.child.stdin).emit('error', new Error('fixture-error'));
    await assert.rejects(p, /fixture-error/); assert.equal(h.child.kills, 1);
  }
});
test('异常 ROI 在创建进程前拒绝', () => {
  for (const invalid of [{ ...region, x: NaN }, { ...region, width: 0 }, { ...region, height: 1.2 }, { ...region, width: 16000001 }]) {
    assert.throws(() => createWinCapture(invalid, { spawn: () => { throw new Error('should-not-spawn'); } }), /无效原生/);
  }
});
