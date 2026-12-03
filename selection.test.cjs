'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const tick = () => new Promise(resolve => setImmediate(resolve));

async function harness({ failOnce = false, cancelOnce = false, diagnostic = false, decodeFails = false, previewGate, previewDecodeFails = false, scrollFails = false, scrollCanceled = false, fullPreviewFails = false, fullPreviewGate, editSourceFails = false, editSourceGate, exportFails = false } = {}) {
  const listeners = new Map(), windowListeners = new Map();
  const captures = new Set();
  const commits = [];
  let cancels = 0;
  let completeScroll;
  const scrolls = [], traces = [], cancelReasons = [], editSources = [], editStates = [];
  let editorInstance;
  const nodes = Object.fromEntries(['desktop', 'box', 'veil', 'hint', 'actions', 'save', 'save-as', 'copy', 'edit', 'editor-root', 'long-preview', 'retake', 'image-viewer', 'viewer-scroll', 'viewer-image', 'viewer-close', 'zoom-in', 'zoom-out', 'zoom-fit', 'zoom-original', 'zoom-label', 'viewer-status', 'selection-more', 'selection-more-toggle', 'fixed-bands', 'confirm-bands', 'scroll-guides', 'content-top', 'content-bottom'].map(id => [id, {
    hidden: ['box', 'actions', 'image-viewer', 'retake'].includes(id), style: {}, textContent: '', disabled: false,
    clientWidth: 900, clientHeight: 600, scrollLeft: 0, scrollTop: 0, focus() { this.focused = true; },
    offsetWidth: 236, offsetHeight: 54, naturalWidth: 2000, naturalHeight: 1600,
    setPointerCapture: id => captures.add(id), hasPointerCapture: id => captures.has(id), releasePointerCapture: id => captures.delete(id),
    setAttribute(key,value) { this[key] = value; }, classList: { toggle() {} },
    decode: async () => {}, addEventListener(type, fn) { this[type] = fn; }
  }]));
  nodes['long-preview'].decode = async () => { if (previewGate) await previewGate; if (previewDecodeFails) throw new Error('SECRET_PREVIEW_ERROR'); };
  const previewTokens = [], fullRequests = [];
  if (decodeFails) nodes.desktop.decode = async () => { throw new Error('SECRET_IMAGE_ERROR'); };
  nodes['selection-more'].contains = target => ['selection-more','selection-more-toggle','fixed-bands'].some(id => target === nodes[id]);
  nodes.actions.contains = target => nodes['selection-more'].contains(target) || target === nodes.actions || target === nodes.save || target === nodes['save-as'] || target === nodes.copy || target === nodes.edit || target === nodes.retake || target === nodes['fixed-bands'] || target === nodes['confirm-bands'];
  nodes['image-viewer'].contains = target => ['image-viewer','viewer-scroll','viewer-image','viewer-close','zoom-in','zoom-out','zoom-fit','zoom-original'].some(id => target === nodes[id]);
  const document = { querySelector: selector => nodes[selector.slice(1)],
    addEventListener(type, fn) { listeners.set(type, fn); },
    body: { style: {}, setPointerCapture: id => captures.add(id), hasPointerCapture: id => captures.has(id),
      releasePointerCapture: id => captures.delete(id) } };
  const selection = { init: async () => ({ dataUrl: 'test' }), ready: async () => {},
    beginScroll: async rect => { scrolls.push(rect); if (scrollFails) throw new Error('选区预检失败'); return scrollCanceled?{started:false,canceled:true}:{ started: true }; },
    onScrollComplete: fn => { completeScroll = fn; },
    previewReady: async token => { previewTokens.push(token); return true; },
    previewImage: async token => { fullRequests.push(token); if (fullPreviewGate) await fullPreviewGate; if (fullPreviewFails) throw new Error('原图读取失败'); return { dataUrl: 'full-resolution', width: 751, height: 6766 }; },
    editSource: async (rect, longToken) => { editSources.push({rect:{...rect},longToken}); if(editSourceGate)await editSourceGate; if(editSourceFails)throw new Error('编辑来源不可用'); return {token:'edit-owned',dataUrl:'original-cropped',width:longToken?751:Math.round(rect.width*2),height:longToken?6766:Math.round(rect.height*2)}; },
    editState: async (token, action) => { editStates.push({token,action}); return true; },
    commit: async (rect, action, longToken, edited) => {
      commits.push({ rect: JSON.parse(JSON.stringify(rect)), action, ...(longToken ? { longToken } : {}), ...(edited?{edited}: {}) });
      if (cancelOnce && commits.length === 1) return { ok: false, canceled: true, errors: [] };
      if (failOnce && commits.length === 1) return { ok: false, errors: ['暂时失败'] };
      return { ok: true };
    }, cancel: async reason => { cancels++; cancelReasons.push(reason); } };
  if (diagnostic) selection.diagnostic = async (event, fields) => { traces.push({ event, fields }); return true; };
  vm.runInNewContext(fs.readFileSync(path.resolve(__dirname, '../renderer/selection.js'), 'utf8'),
    { document, window: { selection, createImageEditor: callbacks => (editorInstance = { isOpen:false, busy:false, hasEdits:true, opens:[], statuses:[], exports:0,
      async open(source){this.opens.push(source);this.isOpen=true;},setBusy(value){this.busy=value;},setStatus(value){this.statuses.push(value);},
      async exportPNG(){this.exports++;if(exportFails)throw new Error('合成失败');return Uint8Array.of(137,80,78,71);},thumbnail:()=> 'edited-thumbnail',
      close(){this.isOpen=false;callbacks.onClose();},reset(){this.isOpen=false;this.resetCalled=true;},commit:callbacks.onCommit }), requestAnimationFrame: fn => queueMicrotask(fn), addEventListener: (type, fn) => windowListeners.set(type, fn) }, innerWidth: 1000, innerHeight: 800 });
  await tick();
  const emit = (type, values = {}) => listeners.get(type)({ button: 0, pointerId: 1, clientX: 0, clientY: 0,
    target: nodes.desktop, preventDefault() {}, ...values });
  const drag = (x, y, endX, endY) => {
    emit('pointerdown', { clientX: x, clientY: y });
    emit('pointermove', { clientX: endX, clientY: endY });
    emit('pointerup', { clientX: endX, clientY: endY });
  };
  const emitViewport = (type, values = {}) => nodes['viewer-scroll'][type]?.({ button: 0, buttons: 1, pointerId: 8, clientX: 100, clientY: 200,
    target: nodes['viewer-image'], preventDefault() {}, ...values });
  return { nodes, commits, scrolls, traces, cancelReasons, editSources, editStates, editor:()=>editorInstance, previewTokens, fullRequests, emitViewport, blur: () => windowListeners.get('blur')?.(), cursor: () => document.body.style.cursor, completeScroll: result => completeScroll(result), cancels: () => cancels, emit, drag };
}

test('更多操作不会误触框选或回车复制，固定栏点击后关闭', async () => {
  const h = await harness(); h.drag(100,100,500,700);
  const menu = h.nodes['selection-more'], toggle = h.nodes['selection-more-toggle'];
  menu.open = true;
  h.emit('pointerdown', { target: toggle, clientX: 400, clientY: 740 });
  assert.equal(menu.open, true);
  h.emit('keydown', { target: toggle, key: 'Enter' }); assert.equal(h.commits.length, 0);
  menu.open = true; h.nodes['fixed-bands'].click(); assert.equal(menu.open, false); assert.equal(h.nodes['scroll-guides'].hidden, false);
  menu.open = true; h.emit('pointerdown', { clientX: 300, clientY: 400 }); assert.equal(menu.open, false);
});

test('固定栏模式两条横线可拖动，滚轮传范围且启动前隐藏横线', async () => {
  const h = await harness(); h.drag(100,100,500,700);
  h.nodes['fixed-bands'].click();
  assert.equal(h.nodes['scroll-guides'].hidden,false);
  h.emit('pointerdown',{target:h.nodes['content-top'],clientX:300,clientY:172});
  h.emit('pointermove',{clientX:300,clientY:180});
  h.emit('pointerup',{clientX:300,clientY:180});
  h.emit('pointerdown',{target:h.nodes['content-bottom'],clientX:300,clientY:568});
  h.emit('pointerup',{clientX:300,clientY:600});
  await h.emit('wheel',{deltaY:100,clientX:300,clientY:300});assert.equal(h.scrolls.length,0,'未确认不按默认横线裁正文');
  h.nodes['confirm-bands'].click();
  await h.emit('wheel',{deltaY:100,clientX:300,clientY:650});
  assert.equal(h.scrolls.length,0,'鼠标在固定尾栏不开始');
  await h.emit('wheel',{deltaY:100,clientX:300,clientY:300});
  assert.equal(h.nodes['scroll-guides'].hidden,true);
  assert.deepEqual(JSON.parse(JSON.stringify(h.scrolls[0])),{x:100,y:100,width:400,height:600,content:{top:80,bottom:500}});
});
test('固定栏标记可关闭，重新框选不沿用旧边界，失败恢复横线', async () => {
  const h = await harness({scrollFails:true}); h.drag(100,100,500,700);h.nodes['fixed-bands'].click();h.nodes['confirm-bands'].click();
  await h.emit('wheel',{deltaY:100,clientX:300,clientY:300});
  assert.equal(h.nodes['scroll-guides'].hidden,false);
  h.nodes['fixed-bands'].click();assert.equal(h.nodes['scroll-guides'].hidden,true);
  h.nodes['fixed-bands'].click();h.drag(50,50,400,650);
  assert.equal(h.nodes['scroll-guides'].hidden,false);assert.equal(h.nodes['fixed-bands']['aria-pressed'],'true');
  assert.equal(h.nodes['confirm-bands'].hidden,false,'选框变化保留模式但需重新确认');
});
test('已确认后普通点击正文不退出固定模式，方向键按1物理像素微调',async()=>{
  const h=await harness();h.drag(100,100,500,700);h.nodes['fixed-bands'].click();h.nodes['confirm-bands'].click();
  h.emit('pointerdown',{clientX:300,clientY:300});h.emit('pointerup',{clientX:300,clientY:300});
  assert.equal(h.nodes['confirm-bands'].hidden,true);
  const before=parseFloat(h.nodes['content-top'].style.top);
  h.nodes['content-top'].keydown({key:'ArrowDown',preventDefault(){}});
  assert.equal(parseFloat(h.nodes['content-top'].style.top)-before,.5);
  assert.equal(h.nodes['confirm-bands'].hidden,false);
  h.nodes['confirm-bands'].click();await h.emit('wheel',{deltaY:100,clientX:300,clientY:300});
  assert.equal(h.scrolls[0].content.top,before+.5);
});
test('光标基线：开始长截图即改普通箭头，不把框选十字带到采集中', async () => {
  const h = await harness(); h.drag(10, 20, 300, 200);
  await h.emit('wheel', { deltaY: 100, clientX: 100, clientY: 100 });
  assert.equal(h.cursor(), 'default');
});

test('长截图预检被拒后恢复选框光标并保留普通截图操作', async () => {
  const h = await harness({ scrollFails: true }); h.drag(10, 20, 300, 200);
  await h.emit('wheel', { deltaY: 100, clientX: 100, clientY: 100 });
  assert.equal(h.cursor(), 'move'); assert.equal(h.nodes.copy.disabled, false);
  assert.match(h.nodes.hint.textContent, /预检失败/); assert.equal(h.cancels(), 0);
});

test('残留基线：没有活动拖动时的pointercancel不清掉已固定选框或错误提示', async () => {
  const h = await harness(); h.drag(10, 20, 210, 220);
  const before = h.nodes.hint.textContent;
  h.emit('pointercancel');
  assert.equal(h.nodes.hint.textContent, before);
  assert.equal(h.nodes.actions.hidden, false);
});

test('底图解码失败记录固定阶段代码，以失败收回而非误报用户取消', async () => {
  const h = await harness({ diagnostic: true, decodeFails: true });
  assert.deepEqual(h.cancelReasons, ['failed']);
  assert.equal(h.traces[0].event, 'renderer-error');
  assert.equal(h.traces[0].fields.errorCode, 'image-decode');
  assert.doesNotMatch(JSON.stringify(h.traces), /SECRET_IMAGE_ERROR/);
  assert.equal(h.commits.length, 0);
});

test('诊断区分收到滚轮与符合启动条件，不记录坐标或滚轮原值', async () => {
  const h = await harness({ diagnostic: true });
  await h.emit('wheel', { deltaY: 120, clientX: 200, clientY: 200 });
  h.drag(100, 100, 400, 300);
  await h.emit('wheel', { deltaY: 120, clientX: 800, clientY: 700 });
  await h.emit('wheel', { deltaY: 120, clientX: 200, clientY: 200 });
  const wheels = h.traces.filter(row => row.event === 'wheel');
  assert.deepEqual(wheels.map(row => row.fields.accepted), [false, false, true]);
  assert.equal(h.scrolls.length, 1); assert.equal(h.commits.length, 0);
  assert.equal(h.traces.find(row => row.event === 'selection-input').fields.width, 300);
  assert.doesNotMatch(JSON.stringify(h.traces), /deltaY|clientX|clientY|dataUrl|fingerprint/);
});

for (const [name, start, end, expected] of [
  ['左边', [100, 200], [80, 200], { x: 80, y: 100, width: 320, height: 200 }],
  ['右边', [400, 200], [450, 200], { x: 100, y: 100, width: 350, height: 200 }],
  ['上边', [250, 100], [250, 70], { x: 100, y: 70, width: 300, height: 230 }],
  ['下边', [250, 300], [250, 350], { x: 100, y: 100, width: 300, height: 250 }],
  ['左上角', [100, 100], [80, 70], { x: 80, y: 70, width: 320, height: 230 }],
  ['右上角', [400, 100], [450, 70], { x: 100, y: 70, width: 350, height: 230 }],
  ['左下角', [100, 300], [80, 350], { x: 80, y: 100, width: 320, height: 250 }],
  ['右下角', [400, 300], [450, 350], { x: 100, y: 100, width: 350, height: 250 }]
]) test(`固定框可从${name}缩放，松手不写出`, async () => {
  const h = await harness(); h.drag(100, 100, 400, 300); h.drag(...start, ...end);
  assert.equal(h.commits.length, 0); await h.nodes.copy.click();
  assert.deepEqual(h.commits[0].rect, expected);
});
test('框内拖动搬移选区且尺寸保持，超出屏幕时夹在边界', async () => {
  const h = await harness(); h.drag(100, 100, 400, 300); h.drag(200, 200, 999, 799);
  await h.nodes.copy.click();
  assert.deepEqual(h.commits[0].rect, { x: 700, y: 600, width: 300, height: 200 });
});
for (const [width, height] of [[12, 12], [12, 80], [80, 12], [2, 2]]) test(`小尺寸 ${width}×${height} 选框中心仍可移动，不被边缘抢走`, async () => {
  const h = await harness(); h.drag(100, 100, 100 + width, 100 + height);
  h.drag(100 + width / 2, 100 + height / 2, 200 + width / 2, 200 + height / 2);
  await h.nodes.copy.click();
  assert.deepEqual(h.commits[0].rect, { x: 200, y: 200, width, height });
});
test('缩小不能反转选框或产生负尺寸，右键恢复初始状态', async () => {
  const h = await harness(); h.drag(100, 100, 400, 300); h.drag(100, 200, 600, 200);
  assert.equal(h.nodes.box.style.width, '2px');
  h.emit('contextmenu');
  assert.equal(h.nodes.hint.textContent, '拖动框选 · Esc 退出');
  assert.equal(h.nodes.box.hidden, true); assert.equal(h.nodes.actions.hidden, true);
  h.drag(50, 60, 200, 220); await h.nodes.copy.click();
  assert.deepEqual(h.commits[0].rect, { x: 50, y: 60, width: 150, height: 160 });
});
test('松手只固定选框，不调用保存／复制', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  await tick();
  assert.equal(h.commits.length, 0);
  assert.equal(h.nodes.box.hidden, false);
  assert.equal(h.nodes.actions.hidden, false);
  assert.match(h.nodes.hint.textContent, /回车复制并退出/);
});
test('随时重框，点确认只提交最后一个选框', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  h.drag(500, 400, 200, 100);
  assert.equal(h.commits.length, 0);
  // 操作按钮的按下事件不得被当成重新框选。
  h.emit('pointerdown', { target: h.nodes.copy });
  await h.nodes.copy.click();
  assert.deepEqual(h.commits, [{ rect: { x: 200, y: 100, width: 300, height: 300 }, action: 'copy' }]);
});
test('第一次右键只清框，第二次右键才退出', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  h.emit('contextmenu');
  assert.equal(h.cancels(), 0);
  assert.equal(h.nodes.box.hidden, true);
  assert.equal(h.nodes.actions.hidden, true);
  h.emit('contextmenu');
  assert.equal(h.cancels(), 1);
  assert.equal(h.commits.length, 0);
});
test('拖动中右键清框，之后左键松开不得提交或复活旧框', async () => {
  const h = await harness();
  h.emit('pointerdown', { clientX: 10, clientY: 20 });
  h.emit('pointermove', { clientX: 100, clientY: 100 });
  h.emit('contextmenu');
  h.emit('pointerup', { clientX: 100, clientY: 100 });
  assert.equal(h.nodes.box.hidden, true);
  assert.equal(h.commits.length, 0);
  assert.equal(h.cancels(), 0);
});
test('回车需有效固定框，连续回车和确认只提交一次', async () => {
  const h = await harness();
  h.emit('keydown', { key: 'Enter' });
  assert.equal(h.commits.length, 0);
  h.drag(10, 20, 100, 100);
  h.emit('keydown', { key: 'Enter' });
  h.emit('keydown', { key: 'Enter' });
  await h.nodes.copy.click();
  assert.equal(h.commits.length, 1);
  assert.equal(h.commits[0].action, 'copy');
});
test('保存按钮直接存到设置的文件夹，另存按钮每次都问位置', async () => {
  const h = await harness();
  h.drag(10, 20, 100, 100);
  h.emit('pointerdown', { target: h.nodes.save });
  await h.nodes.save.click();
  assert.equal(h.commits.length, 1);
  assert.equal(h.commits[0].action, 'save-quick', '直接保存不弹另存框');
});
test('另存按钮每次都问位置，走弹框那条', async () => {
  const h = await harness();
  h.drag(10, 20, 100, 100);
  h.emit('pointerdown', { target: h.nodes['save-as'] });
  await h.nodes['save-as'].click();
  assert.equal(h.commits.length, 1);
  assert.equal(h.commits[0].action, 'save');
});
test('失败后保留框和两个按钮，可改选另一动作', async () => {
  const h = await harness({ failOnce: true });
  h.drag(10, 20, 100, 100);
  await h.nodes.copy.click();
  assert.equal(h.nodes.box.hidden, false);
  assert.equal(h.nodes.copy.disabled, false);
  assert.equal(h.nodes.save.disabled, false);
  assert.match(h.nodes.hint.textContent, /暂时失败/);
  await h.nodes.save.click();
  assert.deepEqual(h.commits.map(item => item.action), ['copy', 'save-quick']);
});
test('取消另存为显示非错误提示，按钮恢复且可以改选复制', async () => {
  const h = await harness({ cancelOnce: true });
  h.drag(10, 20, 100, 100);
  await h.nodes['save-as'].click();
  assert.equal(h.nodes.box.hidden, false);
  assert.equal(h.nodes.copy.disabled, false);
  assert.equal(h.nodes.save.disabled, false);
  assert.match(h.nodes.hint.textContent, /已取消保存/);
  assert.doesNotMatch(h.nodes.hint.textContent, /未完成/);
  await h.nodes.copy.click();
  assert.deepEqual(h.commits.map(item => item.action), ['save', 'copy']);
});
test('框内向下滚轮启动长截图但不写出，完成后提交完整长图 token', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  await h.emit('wheel', { deltaY: 100, clientX: 100, clientY: 100 });
  assert.equal(h.scrolls.length, 1);
  assert.equal(h.commits.length, 0);
  await h.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'data:test' });
  assert.deepEqual(h.previewTokens, ['long-token']); assert.equal(h.cursor(), 'default');
  h.emit('pointermove'); assert.equal(h.cursor(), 'default');
  assert.equal(h.nodes['long-preview'].hidden, false);
  await h.nodes.copy.click();
  assert.equal(h.commits[0].longToken, 'long-token');
});
test('完成图只接受明确重新框选，失焦或右键不清图不复制，诊断区分是否执行',async()=>{
 for(const source of ['retake','context-menu']){
  const h=await harness({diagnostic:true});h.drag(10,20,300,200);
  await h.completeScroll({ok:true,token:'long-token',width:580,height:1800,preview:'data:test'});
  h.blur();assert.equal(h.nodes['long-preview'].hidden,false);assert.equal(h.cancels(),0);assert.equal(h.commits.length,0);
  if(source==='retake')h.nodes.retake.click();else h.emit('contextmenu');
  const row=h.traces.find(x=>x.event==='selection-dismiss');assert.equal(row.fields.dismissSource,source);assert.equal(row.fields.hasLongImage,true);
  assert.equal(row.fields.accepted,source==='retake');assert.equal(h.nodes['long-preview'].hidden,source==='retake');assert.equal(h.cancels(),0);
  if(source==='context-menu'){await h.nodes.copy.click();assert.equal(h.commits[0].longToken,'long-token','右键之后仍能复制原长图');}
 }
});
test('缩略图Esc明确传递取消来源，仍不触发复制',async()=>{
 const h=await harness();h.drag(10,20,300,200);await h.completeScroll({ok:true,token:'long-token',width:580,height:1800,preview:'data:test'});
 h.emit('keydown',{key:'Escape'});assert.deepEqual(h.cancelReasons,['escape-key']);assert.equal(h.commits.length,0);
});
test('无浮条确认返回只恢复框选操作，不记计算失败且可再次开始',async()=>{
 const h=await harness({scrollCanceled:true,diagnostic:true});h.drag(10,20,300,200);
 for(let i=1;i<=2;i++){h.emit('wheel',{clientX:100,clientY:100,deltaY:30});await tick();assert.equal(h.scrolls.length,i);assert.match(h.nodes.hint.textContent,/已返回框选/);assert.equal(h.nodes.copy.disabled,false);}
 assert.equal(h.traces.some(x=>x.event==='worker-error'),false);assert.equal(h.cancels(),0);
});
test('完成长图缩略图恢复周边暗幕，隐藏选框而不遮住缩略图',async()=>{
 const h=await harness();h.drag(10,20,300,200);assert.equal(h.nodes.veil.hidden,true);
 await h.completeScroll({ok:true,token:'long-token',width:580,height:1800,preview:'data:test'});
 assert.equal(h.nodes.veil.hidden,false);assert.equal(h.nodes.box.hidden,true);assert.equal(h.nodes['long-preview'].hidden,false);
 h.emit('pointerdown',{clientX:100,clientY:100,target:h.nodes['long-preview']});await tick();
 h.nodes['viewer-close'].click();assert.equal(h.nodes.veil.hidden,false);assert.equal(h.nodes['long-preview'].hidden,false);
});
test('长图解码和布局确认前禁用保存复制，完成后才发送就绪确认', async () => {
  let release; const gate = new Promise(resolve => { release = resolve; });
  const h = await harness({ previewGate: gate }); h.drag(10, 20, 300, 200);
  const pending = h.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'data:test' });
  assert.equal(h.nodes.save.disabled, true); assert.equal(h.nodes.copy.disabled, true);
  assert.deepEqual(h.previewTokens, []); await h.nodes.copy.click(); assert.equal(h.commits.length, 0);
  release(); await pending;
  assert.deepEqual(h.previewTokens, ['long-token']); assert.equal(h.nodes.copy.disabled, false);
});
test('缩略图解码失败只降级显示，保留完整长图与原图预览和复制入口', async () => {
  const h = await harness({ previewDecodeFails: true, diagnostic: true }); h.drag(10, 20, 300, 200);
  await h.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'data:test' });
  assert.deepEqual(h.previewTokens, ['long-token']); assert.deepEqual(h.cancelReasons, []);
  assert.equal(h.traces.at(-1).fields.errorCode, 'preview-decode');
  assert.doesNotMatch(JSON.stringify(h.traces), /SECRET_PREVIEW_ERROR/); assert.equal(h.commits.length, 0);
  assert.match(h.nodes.hint.textContent, /仍可保存或复制/);
  h.emit('pointerdown', { clientX: 100, clientY: 100 }); await tick();
  assert.equal(h.nodes['viewer-image'].src, 'full-resolution');
  await h.nodes.copy.click(); assert.equal(h.commits[0].longToken, 'long-token');
});

test('明确点重新框选后不带旧长图 token，仍能生成普通截图', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  await h.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'data:test' });
  await h.nodes.retake.click();
  h.drag(30, 40, 100, 100);
  await h.nodes.copy.click();
  assert.equal(h.commits[0].longToken, undefined);
  assert.equal(h.nodes['long-preview'].hidden, true);
});
test('点击长图进入原图预览，缩放滚动和返回都不丢长图token', async () => {
  const h = await harness(); h.drag(10, 20, 300, 200);
  await h.completeScroll({ ok: true, token: 'long-token', width: 751, height: 6766, preview: 'thumbnail' });
  assert.deepEqual(h.fullRequests, [], '只看缩略图时不传输大原图');
  h.emit('pointerdown', { clientX: 100, clientY: 100, target: h.nodes['long-preview'] }); await tick();
  assert.deepEqual(h.fullRequests, ['long-token']);
  assert.equal(h.nodes['image-viewer'].hidden, false); assert.equal(h.nodes['viewer-image'].src, 'full-resolution');
  assert.equal(h.nodes['long-preview'].hidden, false);
  await h.nodes['zoom-original'].click(); assert.equal(h.nodes['viewer-image'].style.width, '751px');
  await h.nodes['zoom-in'].click(); assert.ok(parseFloat(h.nodes['viewer-image'].style.width) > 751);
  let trapped = false;
  h.emit('keydown', { key: 'Tab', target: h.nodes.copy, preventDefault() { trapped = true; } });
  assert.equal(trapped, true); assert.equal(h.nodes['zoom-out'].focused, true);
  h.emit('keydown', { key: 'Enter', target: h.nodes['zoom-original'] }); assert.equal(h.commits.length, 0);
  h.emit('wheel', { deltaY: 100, clientX: 100, clientY: 100, target: h.nodes['viewer-image'] });
  assert.equal(h.scrolls.length, 0, '预览滚轮不能重新启动长截图');
  h.emit('contextmenu', { target: h.nodes['viewer-image'] }); assert.equal(h.nodes['long-preview'].hidden, false);
  h.emit('keydown', { key: 'Escape' }); assert.equal(h.nodes['image-viewer'].hidden, true); assert.equal(h.cancels(), 0);
  await h.nodes.copy.click(); assert.equal(h.commits[0].longToken, 'long-token');
});
test('点长图外面不静默重框，原图读取失败仍可保存复制', async () => {
  const h = await harness({ fullPreviewFails: true }); h.drag(10, 20, 300, 200);
  await h.completeScroll({ ok: true, token: 'long-token', width: 751, height: 6766, preview: 'thumbnail' });
  h.emit('pointerdown', { clientX: 900, clientY: 700 }); assert.equal(h.nodes['long-preview'].hidden, false);
  h.emit('pointerdown', { clientX: 100, clientY: 100 }); await tick();
  assert.match(h.nodes['viewer-status'].textContent, /原图读取失败/); assert.equal(h.cancels(), 0);
  await h.nodes.save.click(); assert.equal(h.commits[0].longToken, 'long-token');
});
test('原图尚在读取时返回，不因迟到结果重开预览或丢掉成图', async () => {
  let release; const gate = new Promise(resolve => { release = resolve; });
  const h = await harness({ fullPreviewGate: gate }); h.drag(10, 20, 300, 200);
  await h.completeScroll({ ok: true, token: 'long-token', width: 751, height: 6766, preview: 'thumbnail' });
  h.emit('pointerdown', { clientX: 100, clientY: 100 }); await h.nodes['viewer-close'].click(); release(); await tick();
  assert.equal(h.nodes['image-viewer'].hidden, true); await h.nodes.copy.click(); assert.equal(h.commits[0].longToken, 'long-token');
});
async function previewHarness() {
  const h = await harness(); h.drag(10, 20, 300, 200);
  await h.completeScroll({ ok: true, token: 'long-token', width: 751, height: 6766, preview: 'thumbnail' });
  h.emit('pointerdown', { clientX: 100, clientY: 100 }); await tick();
  h.nodes['viewer-scroll'].scrollLeft = 120; h.nodes['viewer-scroll'].scrollTop = 300;
  return h;
}
test('原图按住左键双轴拖动，异指针不串入，松手停止且不重框', async () => {
  const h = await previewHarness(), v = h.nodes['viewer-scroll'];
  h.emitViewport('pointerdown'); assert.equal(v.hasPointerCapture(8), true); assert.equal(v.style.cursor, 'grabbing');
  h.emitViewport('pointermove', { pointerId: 9, clientY: 0 }); assert.equal(v.scrollTop, 300);
  h.emitViewport('pointermove', { clientX: 40, clientY: 100 }); assert.equal(v.scrollLeft, 180); assert.equal(v.scrollTop, 400);
  h.emitViewport('pointermove', { clientX: 300, clientY: 600 }); assert.equal(v.scrollLeft, 0); assert.equal(v.scrollTop, 0);
  h.emitViewport('pointerup'); assert.equal(v.hasPointerCapture(8), false);
  h.emitViewport('pointermove', { clientY: 0 }); assert.equal(v.scrollTop, 0);
  assert.equal(h.nodes['image-viewer'].hidden, false); await h.nodes.copy.click(); assert.equal(h.commits[0].longToken, 'long-token');
});
for (const end of ['pointercancel','lostpointercapture','blur','buttons-up','right-only','zoom','close','retake']) test(`预览拖动遇到${end}立即释放，不留粘拖`, async () => {
  const h = await previewHarness(), v = h.nodes['viewer-scroll']; h.emitViewport('pointerdown'); assert.equal(v.hasPointerCapture(8), true);
  if (end === 'blur') h.blur();
  else if (end === 'buttons-up' || end === 'right-only') h.emitViewport('pointermove', { buttons: end === 'right-only' ? 2 : 0 });
  else if (end === 'zoom') h.nodes['zoom-in'].click();
  else if (end === 'close') h.nodes['viewer-close'].click();
  else if (end === 'retake') h.nodes.retake.click();
  else h.emitViewport(end);
  assert.equal(v.hasPointerCapture(8), false); assert.notEqual(v.style.cursor, 'grabbing');
  const top = v.scrollTop; h.emitViewport('pointermove', { clientY: 0 }); assert.equal(v.scrollTop, top);
});
test('只从图片左键启动拖动，滚动条空白、其他按钮及第二指针不抢手势', async () => {
  const h = await previewHarness(), v = h.nodes['viewer-scroll'];
  for (const input of [{button:1},{button:2},{isPrimary:false},{target:v},{target:h.nodes.save}]) {
    h.emitViewport('pointerdown', input); assert.equal(v.hasPointerCapture(8), false);
  }
  h.emitViewport('pointerdown'); h.emitViewport('pointerdown', {pointerId:9});
  assert.equal(v.hasPointerCapture(8), true); assert.equal(v.hasPointerCapture(9), false); h.emitViewport('pointerup');
});
test('预览普通滚轮保留原生滚动并释放拖动，Ctrl滚轮仍缩放而不重启截图', async () => {
  const h = await previewHarness(), v = h.nodes['viewer-scroll']; h.emitViewport('pointerdown'); assert.equal(v.hasPointerCapture(8), true); let prevented = false;
  h.emit('wheel', {deltaY:100,target:h.nodes['viewer-image'],preventDefault(){prevented=true}});
  assert.equal(prevented, false); assert.equal(v.hasPointerCapture(8), false);
  const width = parseFloat(h.nodes['viewer-image'].style.width);
  h.emit('wheel', {deltaY:-100,ctrlKey:true,target:h.nodes['viewer-image'],preventDefault(){prevented=true}});
  assert.equal(prevented, true); assert.ok(parseFloat(h.nodes['viewer-image'].style.width)>width); assert.equal(h.scrolls.length,0);
});
test('贴边选框的两个按钮仍在屏幕内', async () => {
  const h = await harness();
  h.drag(990, 790, 1000, 800);
  const x = parseFloat(h.nodes.actions.style.left);
  const y = parseFloat(h.nodes.actions.style.top);
  assert.ok(x >= 0 && x + h.nodes.actions.offsetWidth <= 1000);
  assert.ok(y >= 0 && y + h.nodes.actions.offsetHeight <= 800);
});
test('P0按钮说明明确复制保存后果、重新框选丢弃和预览缩放不改尺寸', () => {
  const html = fs.readFileSync(path.join(__dirname, '../renderer/selection.html'), 'utf8');
  const tag = id => html.match(new RegExp(`<button\\b[^>]*\\bid="${id}"[^>]*>`))[0];
  assert.match(tag('save'), /title="[^"]*直接保存到设置好的文件夹，不弹窗[^"]*成功后退出"/);
  assert.match(tag('save-as'), /title="[^"]*从上次那个文件夹开始[^"]*成功后退出"/);
  assert.match(tag('copy'), /title="复制图片到剪贴板并退出，不自动保存文件"/);
  assert.match(tag('retake'), /title="[^"]*丢弃当前成图及编辑[^"]*尚未保存的内容将不再保留"/);
  for (const id of ['zoom-in', 'zoom-out', 'zoom-fit', 'zoom-original']) assert.match(tag(id), /title="[^"]*图片尺寸不变"/);
  assert.match(tag('viewer-close'), /title="[^"]*图片保留[^"]*Esc"/);
});
test('P0阶段提示对应原有操作，不额外提交或改变重框行为', async () => {
  const h = await harness(); h.drag(10, 20, 300, 200);
  assert.match(h.nodes.hint.textContent, /回车复制并退出/);
  assert.equal(h.commits.length, 0);
  await h.completeScroll({ ok: true, token: 'long-token', width: 751, height: 6766, preview: 'thumbnail' });
  await h.emit('wheel', { deltaY: 100, clientX: 100, clientY: 100 });
  assert.match(h.nodes.hint.textContent, /重来请点「重新框选」/);
  assert.equal(h.scrolls.length, 0); assert.equal(h.commits.length, 0);
  h.nodes.retake.click();
  assert.equal(h.nodes['long-preview'].hidden, true); assert.equal(h.cancels(), 0);
});
for(const long of [false,true])test(`普通/长图预览共用编辑并从统一出口提交原尺寸PNG（long=${long}）`,async()=>{
  const h=await harness();h.drag(10,20,300,200);
  if(long)await h.completeScroll({ok:true,token:'long-token',width:751,height:6766,preview:'thumbnail'});
  await h.nodes.edit.click();assert.equal(h.editor().isOpen,true);assert.equal(h.commits.length,0);
  assert.equal(h.editSources[0].longToken,long?'long-token':undefined);assert.equal(h.editor().opens[0].dataUrl,'original-cropped');
  h.editor().close();assert.equal(h.nodes['long-preview'].src,'edited-thumbnail');assert.equal(h.nodes.retake.hidden,false);
  h.drag(20,30,400,400);await h.emit('wheel',{deltaY:120,clientX:100,clientY:100});assert.equal(h.scrolls.length,0);
  await h.nodes.edit.click();assert.equal(h.editor().opens.length,2);assert.equal(h.editSources.length,1,'重开复用文档，不重新取原图覆盖标注');
  await h.editor().commit('copy');assert.equal(h.commits.length,1);assert.equal(h.commits[0].edited.token,'edit-owned');
  assert.deepEqual([...h.commits[0].edited.png],[137,80,78,71]);assert.equal(h.commits[0].rect.width,290);assert.equal(h.editor().exports,1);
});
test('编辑合成失败不提交原图，编辑保持可用',async()=>{
  const h=await harness({exportFails:true});h.drag(10,20,300,200);await h.nodes.edit.click();await h.editor().commit('copy');
  assert.equal(h.commits.length,0);assert.equal(h.editor().busy,false);assert.equal(h.editor().isOpen,true);assert.match(h.editor().statuses.at(-1),/合成失败/);assert.equal(h.nodes.copy.disabled,false);
});
test('取消编辑后的另存为保留编辑，可改复制同一结果',async()=>{
  const h=await harness({cancelOnce:true});h.drag(10,20,300,200);await h.nodes.edit.click();await h.editor().commit('save');
  assert.equal(h.editor().isOpen,true);assert.equal(h.editor().busy,false);assert.equal(h.nodes.copy.disabled,false);
  await h.editor().commit('copy');assert.equal(h.commits.length,2);assert.equal(h.commits[0].edited.token,h.commits[1].edited.token);assert.equal(h.commits[1].action,'copy');
});
test('编辑打开失败不丢原选框、释放会话且普通复制仍可用',async()=>{
  const h=await harness({editSourceFails:true});h.drag(10,20,300,200);await h.nodes.edit.click();assert.equal(h.nodes.copy.disabled,false);assert.match(h.nodes.hint.textContent,/成图仍保留/);
  await h.nodes.copy.click();assert.equal(h.commits.length,1);assert.equal(h.commits[0].edited,undefined);
});
test('编辑读取中不重框不复制；返回后重新框选显式丢弃旧会话',async()=>{
  let release;const gate=new Promise(resolve=>{release=resolve});const h=await harness({editSourceGate:gate});h.drag(10,20,300,200);
  const opening=h.nodes.edit.click();h.drag(20,30,500,500);h.emit('keydown',{key:'Enter'});assert.equal(h.commits.length,0);release();await opening;
  h.editor().close();h.nodes.retake.click();await tick();assert.equal(h.editor().resetCalled,true);assert.equal(h.editStates.at(-1).action,'discard');
  h.drag(20,30,200,100);await h.nodes.copy.click();assert.equal(h.commits[0].edited,undefined);assert.equal(h.commits[0].rect.width,180);
});
test('长截图独立短提示突出滚轮与上下键，状态行不堆操作说明',async()=>{
 const h=await harness();h.drag(100,100,500,700);
 assert.match(h.nodes.hint.textContent,/像素 · 回车复制并退出 · Esc 退出/);
 assert.ok(h.nodes.hint.textContent.length<55);
 const html=fs.readFileSync(path.join(__dirname,'../renderer/selection.html'),'utf8');
 assert.match(html,/<aside id="long-capture-tip"[^>]*><strong>滚轮 \/ ↑↓ <span>开启长截图<\/span><\/strong><small>鼠标放选区内 · 页面需可滚动<\/small><\/aside>/);
});
for(const key of ['ArrowUp','ArrowDown'])test(`${key}可进入长截图，重复按键不重复创建、不保存复制`,async()=>{
 const h=await harness();h.drag(100,100,500,700);let prevented=false;
 const first=h.emit('keydown',{key,preventDefault(){prevented=true;}});h.emit('keydown',{key,repeat:true});await first;
 assert.equal(prevented,true);assert.equal(h.scrolls.length,1);assert.equal(h.commits.length,0);assert.match(h.nodes.hint.textContent,/等选区界面收起.*↑↓/);
});
test('方向键不抢编辑、预览、固定栏微调、工具栏与修饰键；未框选不启动',async()=>{
 const h=await harness();h.emit('keydown',{key:'ArrowDown'});assert.equal(h.scrolls.length,0);h.drag(100,100,500,700);
 for(const target of [h.nodes.edit,h.nodes.save,h.nodes['content-top'],h.nodes['content-bottom']])h.emit('keydown',{key:'ArrowDown',target});
 for(const modifier of ['ctrlKey','shiftKey','altKey','metaKey'])h.emit('keydown',{key:'ArrowDown',[modifier]:true});
 h.emit('keydown',{key:'ArrowDown',defaultPrevented:true});assert.equal(h.scrolls.length,0);
 await h.nodes.edit.click();h.emit('keydown',{key:'ArrowDown'});assert.equal(h.scrolls.length,0);
 const p=await previewHarness();p.emit('keydown',{key:'ArrowUp',target:p.nodes['viewer-scroll']});assert.equal(p.scrolls.length,0);
});
test('固定栏上下键启动仍需先确认范围，向上滚轮同样能进入模式',async()=>{
 const h=await harness();h.drag(100,100,500,700);h.nodes['fixed-bands'].click();await h.emit('keydown',{key:'ArrowDown'});assert.equal(h.scrolls.length,0);assert.match(h.nodes.hint.textContent,/确认范围/);
 h.nodes['confirm-bands'].click();await h.emit('keydown',{key:'ArrowUp'});assert.equal(h.scrolls.length,1);assert.ok(h.scrolls[0].content);
 const w=await harness();w.drag(100,100,500,700);await w.emit('wheel',{deltaY:-100,clientX:300,clientY:300});assert.equal(w.scrolls.length,1);
});

test('编辑后的普通缩略图键盘打开编辑，不误触复制',async()=>{
  const h=await harness();h.drag(10,20,300,200);await h.nodes.edit.click();h.editor().close();
  h.emit('keydown',{key:'Enter',target:h.nodes['long-preview']});await tick();assert.equal(h.commits.length,0);assert.equal(h.editor().isOpen,true);
});
