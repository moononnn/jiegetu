'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
function harness(platform = 'win32') {
  let api, accept = true, resolveBegin;
  const calls = [];
  const electron = { contextBridge: { exposeInMainWorld(_name, value) { api = value; } }, ipcRenderer: {
    on() {}, removeListener() {}, invoke(name, ...args) {
      calls.push({ name, args });
      if (name === 'shot:init') return Promise.resolve({ diagnosticEnabled: false });
      if (name === 'shot:scroll-begin') return new Promise(resolve => { resolveBegin = resolve; });
      return Promise.resolve(accept);
    }
  } };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../main/selection-preload.cjs'), 'utf8'), {
    process: { platform },
    require: name => { assert.equal(name, 'electron'); return electron; }
  });
  return { api, calls, finish: () => resolveBegin({ started: true }), rejectRecords: () => { accept = false; } };
}
test('Windows 同步标明原生源，原生帧请求只透传本轮token', async () => {
  const h = harness(); assert.equal(h.api.captureMode, 'windows-native'); await h.api.nativeFrame('owned-token');
  assert.equal(h.calls[0].name, 'shot:scroll-frame'); assert.deepEqual(Array.from(h.calls[0].args), ['owned-token']);
  assert.equal(harness('linux').api.captureMode, 'media');
});
test('原图预览只透传当前长图token，不扩大文件读取入口', async () => {
  const h = harness(); await h.api.previewImage('long-token');
  assert.equal(h.calls[0].name, 'shot:preview-image'); assert.deepEqual(Array.from(h.calls[0].args), ['long-token']);
});
test('普通截图不发送排查事件；正常长截图IPC尚未返回时已允许worker记录', async () => {
  const h = harness(); await h.api.init();
  assert.equal(await h.api.diagnostic('wheel', { inside: true }), false);
  assert.equal(h.calls.some(call => call.name === 'shot:diagnostic'), false);
  const begin = h.api.beginScroll({ x: 1, y: 2, width: 100, height: 200 });
  assert.equal(await h.api.diagnostic('worker-start', {}), true);
  assert.equal(await h.api.diagnostic('media-request', {}), true);
  h.finish(); await begin;
  h.rejectRecords(); assert.equal(await h.api.diagnostic('sample', {}), false);
  const before = h.calls.length; await h.api.diagnostic('sample', {}); assert.equal(h.calls.length, before);
  const next = h.api.beginScroll({ width: 100, height: 200 });
  await h.api.diagnostic('worker-start', {}); assert.ok(h.calls.length > before + 1);
  h.finish(); await next;
});
test('编辑桥接仅暴露来源和会话操作，完整PNG作为第四参透传',async()=>{
  const h=harness(),rect={x:1,y:2,width:100,height:200},edited={token:'owned-edit',png:Uint8Array.of(137,80,78,71)};
  await h.api.editSource(rect,'long-owned');await h.api.editState('owned-edit','close');await h.api.commit(rect,'copy','long-owned',edited);
  assert.deepEqual(h.calls.map(item=>item.name),['shot:edit-source','shot:edit-state','shot:commit']);
  assert.equal(h.calls[0].args[0],rect);assert.equal(h.calls[0].args[1],'long-owned');assert.equal(h.calls[2].args[3],edited);
  assert.equal(h.api.readFile,undefined);assert.equal(h.api.invoke,undefined);
});
