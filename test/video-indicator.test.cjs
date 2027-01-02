'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const root = path.join(__dirname, '..', 'renderer');
const IDS = ['state', 'clock', 'start', 'pause', 'stop', 'cancel', 'audio-options', 'audio-system', 'audio-mic'];
function boot() {
  const nodes = Object.fromEntries(IDS.map(id => [id, { hidden: false, checked: false, textContent: '', addEventListener(type, fn) { this[type] = fn; } }]));
  const actions = []; let notify;
  const context = { document: { querySelector: s => nodes[s.slice(1)] }, video: { action: async (action, choices) => { actions.push({ action, choices }); return true; }, onIndicator: fn => { notify = fn; } }, setInterval: () => 1, clearInterval() {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'video-indicator.js'), 'utf8'), context);
  return { nodes, actions, notify: payload => notify(payload) };
}
test('视频指示条外链样式，开始、暂停、继续和保存状态可见', async () => {
  const html = fs.readFileSync(path.join(root, 'video-indicator.html'), 'utf8');
  assert.match(html, /style-src 'self'/);
  assert.doesNotMatch(html, /<style\b|\sstyle=/i);
  assert.match(html, /href="video-indicator\.css"/);
  assert.match(html, /type="checkbox" id="audio-system"/);
  assert.match(html, /type="checkbox" id="audio-mic"/);
  assert.doesNotMatch(html, /\bchecked\b/);
  assert.ok(fs.readFileSync(path.join(root, 'video-indicator.css'), 'utf8').includes('#start'));
  const { nodes, actions, notify } = boot();
  assert.equal(nodes.state.textContent, '准备就绪', '准备态不重复操作教学');
  assert.doesNotMatch(html, /点击开始录制|选好声音再开始/);
  assert.equal(nodes.start.hidden, false); assert.equal(nodes.stop.hidden, true);
  assert.equal(nodes['audio-system'].checked, false); assert.equal(nodes['audio-mic'].checked, false);
  nodes['audio-mic'].checked = true;
  await nodes.start.click(); assert.equal(actions[0].action, 'start');
  assert.equal(actions[0].choices.systemAudio, false); assert.equal(actions[0].choices.microphone, true);
  assert.equal(nodes['audio-options'].hidden, true); assert.equal(nodes['audio-mic'].disabled, true);
  await nodes.start.click(); assert.equal(actions.length, 1, '不可重入');
  notify({ state: 'recording' }); assert.equal(nodes.pause.hidden, false); assert.equal(nodes.stop.hidden, false);
  await nodes.pause.click(); assert.equal(actions[1].action, 'pause');
  notify({ state: 'paused' }); assert.equal(nodes.pause.textContent, '继续');
  await nodes.pause.click(); assert.equal(actions[2].action, 'resume');
  notify({ state: 'unsaved' }); assert.equal(nodes.start.textContent, '重试保存');
});

test('主进程推来的 starting/saving 被采纳，saved 用中文；迟到 starting 不回退，纯文案推送不改准备态', async () => {
  const { nodes, actions, notify } = boot();
  notify({ message: '准备好了，点击开始录制' });
  assert.equal(nodes.state.textContent, '准备就绪', '只有文案、没有阶段的消息不采纳，准备态保持短文案');

  // 用户点开始：本地先进入准备态，随后主进程的 starting 推送不改变状态
  await nodes.start.click();
  notify({ state: 'starting', message: '正在准备…' });
  assert.equal(nodes.state.textContent, '正在准备…');
  assert.equal(nodes.start.hidden, true); assert.equal(nodes.cancel.hidden, false);

  // 录起来后再收到迟到的 starting：不回退，暂停/结束仍是录制的样子
  notify({ state: 'recording' });
  notify({ state: 'starting', message: '正在准备…' });
  assert.equal(nodes.state.textContent, '正在录制');
  assert.equal(nodes.pause.hidden, false); assert.equal(nodes.stop.hidden, false); assert.equal(nodes.pause.textContent, '暂停');

  // 暂停/继续的既有往返不变
  await nodes.pause.click(); assert.equal(actions.at(-1).action, 'pause');
  notify({ state: 'paused' }); assert.equal(nodes.state.textContent, '已暂停'); assert.equal(nodes.pause.textContent, '继续');
  await nodes.pause.click(); assert.equal(actions.at(-1).action, 'resume');
  notify({ state: 'recording' }); assert.equal(nodes.state.textContent, '正在录制'); assert.equal(nodes.pause.textContent, '暂停');

  // 主进程直接推 saving（录制中/由主进程发起保存）：进入保存态，动作键收起、计时保留
  notify({ state: 'saving', message: '正在收尾…' });
  assert.equal(nodes.state.textContent, '正在收尾…');
  assert.equal(nodes.stop.hidden, true); assert.equal(nodes.pause.hidden, true); assert.equal(nodes.cancel.hidden, true); assert.equal(nodes.clock.hidden, false);
  notify({ state: 'saving' });
  assert.equal(nodes.state.textContent, '正在保存…', 'saving 无 message 用中文默认文案');

  // 用户按结束：本地的「正在保存…」与随后主进程的 saving 回包衔接
  const fresh = boot();
  await fresh.nodes.start.click();
  fresh.notify({ state: 'recording' });
  await fresh.nodes.stop.click();
  assert.equal(fresh.actions.at(-1).action, 'stop');
  assert.equal(fresh.nodes.state.textContent, '正在保存…');
  assert.equal(fresh.nodes.cancel.hidden, true);
  fresh.notify({ state: 'saving', message: '正在收尾…' });
  assert.equal(fresh.nodes.state.textContent, '正在收尾…');

  // 保存未成：未保存可重试；重试保存仍走 saving → saved，saved 显示中文
  fresh.notify({ state: 'unsaved', message: '保存失败' });
  assert.equal(fresh.nodes.start.textContent, '重试保存'); assert.equal(fresh.nodes.start.hidden, false);
  await fresh.nodes.start.click();
  assert.equal(fresh.actions.at(-1).action, 'retry-save');
  assert.equal(fresh.nodes.state.textContent, '正在保存…');
  fresh.notify({ state: 'saved' });
  assert.equal(fresh.nodes.state.textContent, '已保存', 'saved 不再直接露出英文状态名');
  assert.equal(fresh.nodes.clock.hidden, true);
});
