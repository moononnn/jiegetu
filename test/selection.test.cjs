'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const tick = () => new Promise(resolve => setImmediate(resolve));

const { detectControlRegions } = require('../renderer/control-regions.js');

// A synthetic frozen frame: a file panel with a list of rows and a popup overlay on top of it.
// Only geometry - no text, no fonts - the same rule the detector follows.
function panelWithPopupFixture(width, height) {
  const data = new Uint8ClampedArray(width * height * 4);
  const set = (x, y, rgb) => {
    if (x < 0 || y < 0 || x >= width || y >= height) return;
    const at = (y * width + x) * 4;
    data[at] = rgb[0]; data[at + 1] = rgb[1]; data[at + 2] = rgb[2]; data[at + 3] = 255;
  };
  for (let y = 0; y < height; y += 1) for (let x = 0; x < width; x += 1) set(x, y, [240, 242, 239]);
  const fill = (x, y, w, h, rgb) => { for (let j = 0; j < h; j += 1) for (let i = 0; i < w; i += 1) set(x + i, y + j, rgb); };
  const border = (x, y, w, h, rgb, thickness = 2) => {
    for (let t = 0; t < thickness; t += 1) {
      for (let i = 0; i < w; i += 1) { set(x + i, y + t, rgb); set(x + i, y + h - 1 - t, rgb); }
      for (let j = 0; j < h; j += 1) { set(x + t, y + j, rgb); set(x + w - 1 - t, y + j, rgb); }
    }
  };
  const textLine = (x, y, w, rgb, thickness = 5) => { for (let j = 0; j < thickness; j += 1) for (let i = 0; i < w; i += 1) set(x + i, y + j, rgb); };
  // The panel behind: a title chip, a search field, rows with a button on the right.
  fill(40, 24, 90, 30, [214, 226, 206]);
  border(60, 66, 320, 34, [190, 198, 188]);
  for (let row = 0; row < 11; row += 1) {
    const y = 120 + row * 38;
    textLine(60, y, 240, [96, 100, 108], 6);
    textLine(320, y, 120, [96, 100, 108], 6);
    border(700, y - 12, 34, 26, [176, 182, 174], 2);
  }
  // The popup on top of the panel: a bordered surface with a title, a thumbnail and three lines.
  const popup = { x: 280, y: 150, width: 340, height: 200 };
  fill(popup.x, popup.y, popup.width, popup.height, [236, 239, 234]);
  border(popup.x, popup.y, popup.width, popup.height, [118, 138, 126], 3);
  textLine(popup.x + 26, popup.y + 24, 120, [70, 74, 80], 8);
  for (let j = 0; j < 56; j += 1) for (let i = 0; i < 56; i += 1) {
    set(popup.x + 26 + i, popup.y + 60 + j, [(i * 7 + j * 13) % 255, (i * 3) % 255, (j * 5) % 255]);
  }
  textLine(popup.x + 104, popup.y + 66, 190, [96, 100, 108], 7);
  textLine(popup.x + 104, popup.y + 92, 170, [96, 100, 108], 7);
  textLine(popup.x + 104, popup.y + 118, 150, [96, 100, 108], 7);
  return { data, popup };
}

// The page hands the detector one bounded sample: the window client scaled to a 768 long edge.
function boundedSample(rgba, width, height, longEdge = 768) {
  const scale = Math.min(1, longEdge / Math.max(width, height));
  const w = Math.round(width * scale), h = Math.round(height * scale);
  const out = new Uint8ClampedArray(w * h * 4);
  for (let y = 0; y < h; y += 1) for (let x = 0; x < w; x += 1) {
    const fx = x / scale, fy = y / scale;
    const x0 = Math.floor(fx), y0 = Math.floor(fy);
    const x1 = Math.min(width - 1, x0 + 1), y1 = Math.min(height - 1, y0 + 1);
    const tx = Math.min(1, fx - x0), ty = Math.min(1, fy - y0);
    for (let c = 0; c < 3; c++) {
      const p00 = (y0 * width + x0) * 4 + c, p10 = (y0 * width + x1) * 4 + c;
      const p01 = (y1 * width + x0) * 4 + c, p11 = (y1 * width + x1) * 4 + c;
      out[(y * w + x) * 4 + c] = (rgba[p00] * (1 - tx) + rgba[p10] * tx) * (1 - ty) + (rgba[p01] * (1 - tx) + rgba[p11] * tx) * ty;
    }
    out[(y * w + x) * 4 + 3] = 255;
  }
  return { data: out, w, h, scale };
}

const overlapArea = (a, b) => Math.max(0, Math.min(a.x + a.width, b.x + b.width) - Math.max(a.x, b.x)) *
    Math.max(0, Math.min(a.y + a.height, b.y + b.height) - Math.max(a.y, b.y));

async function harness({ viewport, failOnce = false, cancelOnce = false, commitResult = null, diagnostic = false, pixelsFrame, sharpGate, decodeFails = false, previewGate, previewDecodeFails = false, scrollFails = false, scrollCanceled = false, fullPreviewFails = false, fullPreviewGate, editSourceFails = false, editSourceGate, editStateFails = null, editStateGate = null, openFails = false, exportFails = false, clipboardFails = false, commitGate, mode = 'single', frame, screens, windowFrame, windowRegions, windowRegionsPending = false, windowRegionsBase, windowRegionsDetailed, visualDetector, controlDetector, withControlWorker = false, visualTimers, withRecognizeText = false, recordFails = false, recordCanceled = false, recordGate, videoError = null, exitKept = false, exitFails = false, exitGate, frameResponse, favoriteCaptureResult, favoriteCaptureFails = null, favoriteCaptureGate, favoriteSetResult, favoriteSetFails = null, favoriteSetGate, favoriteGroupsList = [] } = {}) {
  const listeners = new Map(), windowListeners = new Map();
  const realSetTimeout = globalThis.setTimeout;
  const localStorageValues = new Map();
  const localStorage = { getItem: key => localStorageValues.get(String(key)) ?? null, setItem: (key, value) => localStorageValues.set(String(key), String(value)) };
  const captures = new Set();
  const canvases = [];
  const commits = [];
  let cancels = 0;
  let completeScroll;
  const recognizePayloads = [];
  const scrolls = [], traces = [], cancelReasons = [], editSources = [], editStates = [], records = [], videos = [], exits = [], previews = [], favorites = [];
  let emitEditorPreview = () => {}, detailPulls = 0;
  const nodes = Object.fromEntries(['desktop-canvas', 'desktop', 'box', 'veil', 'hint', 'actions', 'save', 'save-as', 'save-more', 'save-menu', 'copy', 'copy-rounded', 'favorite', 'favorite-more', 'favorite-label', 'favorite-panel', 'rebox-confirm', 'rebox-confirm-keep', 'rebox-confirm-discard', 'stash', 'edit', 'record-gif', 'record-video', 'audio-system', 'audio-mic', 'long-preview', 'retake', 'image-editor', 'image-viewer', 'viewer-scroll', 'viewer-image', 'viewer-close', 'zoom-in', 'zoom-out', 'zoom-fit', 'zoom-original', 'zoom-label', 'viewer-status'].map(id => [id, {
    hidden: ['box', 'actions', 'image-viewer', 'retake', 'copy-rounded', 'rebox-confirm', 'save-menu'].includes(id), style: {}, textContent: '', disabled: false,
    clientWidth: 900, clientHeight: 600, scrollLeft: 0, scrollTop: 0, focus() { this.focused = true; },
    offsetWidth: 236, offsetHeight: 54, naturalWidth: 2000, naturalHeight: 1600,
    setPointerCapture: id => captures.add(id), hasPointerCapture: id => captures.has(id), releasePointerCapture: id => captures.delete(id),
    setAttribute(key,value) { this[key] = value; }, getAttribute(key) { return this[key]; }, classList: { toggle() {} },
    decode: async () => {}, addEventListener(type, fn) { this[type] = fn; }, children: [], append(...items) { this.children.push(...items); }
  }]));
  nodes['favorite-panel'].querySelector = selector => selector === '.fav-quick-tip' ? nodes['favorite-panel'].children.find(node => node.className === 'fav-quick-tip') : null;
  nodes['favorite-panel'].classList = { classes: new Set(), toggle(name, force) { if (force) this.classes.add(name); else this.classes.delete(name); }, contains(name) { return this.classes.has(name); } };
  nodes['long-preview'].decode = async () => { if (previewGate) await previewGate; if (previewDecodeFails) throw new Error('SECRET_PREVIEW_ERROR'); };
  // 选框几何写入计数：拖动优化后几何没变时不应再写 style。
  const boxStyleWrites = [];
  nodes.box.style = new Proxy({}, { set(target, prop, value) { boxStyleWrites.push([prop, value]); target[prop] = value; return true; } });
  const previewTokens = [], fullRequests = [];
  if (decodeFails) nodes.desktop.decode = async () => { throw new Error('SECRET_IMAGE_ERROR'); };
  nodes.actions.contains = target => [nodes.actions, nodes.save, nodes['save-as'], nodes['save-more'], nodes['save-menu'], nodes.copy, nodes['copy-rounded'], nodes.stash, nodes.edit, nodes.retake, nodes['record-gif'], nodes['record-video'], nodes.favorite, nodes['favorite-more'], nodes['favorite-panel']].includes(target);
  nodes['image-viewer'].contains = target => ['image-viewer','viewer-scroll','viewer-image','viewer-close','zoom-in','zoom-out','zoom-fit','zoom-original'].some(id => target === nodes[id]);
  const canvasPutSizes = [];
  const canvasPuts = [];
  nodes['desktop-canvas'].getContext = () => ({ putImageData(image) { canvasPutSizes.push([image.width, image.height]); canvasPuts.push({ width: image.width, height: image.height, data: image.data, buffer: image.data.buffer }); } });
  const document = { querySelector: selector => nodes[selector.slice(1)], title: '截个图 · 框选截图',
    addEventListener(type, fn) { listeners.set(type, fn); },
    createElement: tag => {
      if (tag !== 'canvas') return { tagName: String(tag || '').toUpperCase(), children: [], className: '', textContent: '', hidden: false, offsetHeight: 50,
        classList: { toggle() {} }, setAttribute(key, value) { this[key] = value; }, getAttribute(key) { return this[key]; },
        addEventListener(type, fn) { this[type] = fn; }, append(...items) { this.children.push(...items); }, focus() { this.focused = true; } };
      const canvas = { width: 0, height: 0 };
      canvas.getContext = () => ({ drawImage() {},
        getImageData() { return { data: new Uint8ClampedArray(Math.max(4, canvas.width * canvas.height * 4)) }; } });
      canvases.push(canvas);
      return canvas;
    },
    body: { style: {}, classList: { classes: new Set(), add(name) { this.classes.add(name); }, remove(name) { this.classes.delete(name); },
      toggle(name, force) { const on = force === undefined ? !this.classes.has(name) : Boolean(force); if (on) this.classes.add(name); else this.classes.delete(name); return on; } },
      setPointerCapture: id => captures.add(id), hasPointerCapture: id => captures.has(id),
      releasePointerCapture: id => { captures.delete(id); listeners.get('lostpointercapture')?.({pointerId:id}); } } };
  const selection = { init: async () => (pixelsFrame
    ? { windowFrame: pixelsFrame, windowRegions: windowRegions ?? [],
      previewUrl: '/_capture/selection/tok/preview.rgba', pixelsUrl: '/_capture/selection/tok/frame.rgba' }
    : mode === 'desktop' ? { mode: 'desktop', frame, screens, windowFrame, windowRegions, windowRegionsPending, dataUrl: 'test' } : { windowFrame, windowRegions, windowRegionsPending, dataUrl: 'test' }), ready: async () => {},
    beginScroll: async rect => { scrolls.push(rect); if (scrollFails) throw new Error('选区预检失败'); return scrollCanceled?{started:false,canceled:true}:{ started: true }; },
    beginRecord: async rect => { records.push({ ...rect }); if (recordGate) await recordGate; if (recordFails) throw new Error('录制预检失败'); return recordCanceled?{started:false,canceled:true}:{ started: true }; },
    beginVideo: async payload => { videos.push(payload); if (videoError) throw new Error(videoError); return { started: true }; },
    onScrollComplete: fn => { completeScroll = fn; },
    favoriteGroups: async () => ({ groups: favoriteGroupsList, total: favoriteGroupsList.length, default: 0 }),
    favoriteCreateGroup: async name => ({ id: 9, name: String(name || '') }),
    favoriteCapture: async (rect, longToken, rounded) => {
      favorites.push({ kind: 'capture', rect: JSON.parse(JSON.stringify(rect)), longToken, rounded });
      if (favoriteCaptureGate) await favoriteCaptureGate;
      if (favoriteCaptureFails) throw new Error(favoriteCaptureFails === true ? '收藏写入失败' : favoriteCaptureFails);
      if (favoriteCaptureResult !== undefined) return typeof favoriteCaptureResult === 'function' ? favoriteCaptureResult({ rect, longToken, rounded }) : favoriteCaptureResult;
      return { id: 7, favorite: true, groups: [] };
    },
    favoriteSet: async (id, value) => {
      favorites.push({ kind: 'set', id, value });
      if (favoriteSetGate) await favoriteSetGate;
      if (favoriteSetFails) throw new Error('收藏状态写入失败');
      if (favoriteSetResult !== undefined) return typeof favoriteSetResult === 'function' ? favoriteSetResult(id, value) : favoriteSetResult;
      return { id, favorite: value === true, groups: [] };
    },
    favoriteSetGroups: async (id, groups) => {
      favorites.push({ kind: 'groups', id, groups: [...groups] });
      return { id, favorite: true, groups: groups.map(groupId => ({ id: groupId, name: '组' + groupId })) };
    },
    previewReady: async token => { previewTokens.push(token); return true; },
    previewImage: async token => { fullRequests.push(token); if (fullPreviewGate) await fullPreviewGate; if (fullPreviewFails) throw new Error('原图读取失败'); return { dataUrl: 'full-resolution', width: 751, height: 6766 }; },
    editSource: async (rect, longToken, warning) => { editSources.push({rect:{...rect},longToken,warning}); if(editSourceGate)await editSourceGate; if(editSourceFails)throw new Error('编辑来源不可用'); return {token:'edit-owned',width:longToken?751:Math.round(rect.width*2),height:longToken?6766:Math.round(rect.height*2)}; },
    editState: async (token, action) => { editStates.push({token,action}); if (editStateGate && action === 'close') await editStateGate; if (editStateFails === action) throw new Error('窗口形态切换失败'); return true; },
    onEditorPreview: callback => { emitEditorPreview = callback; },
    requestExit: async (token, source) => { exits.push({ token, source }); if (exitGate) await exitGate; if (exitFails) throw new Error('退出确认失败'); return !exitKept; },
    commit: async (rect, action, longToken, edited, rounded) => {
      commits.push({ rect: JSON.parse(JSON.stringify(rect)), action, ...(longToken ? { longToken } : {}), ...(edited?{edited}: {}), ...(rounded?{rounded}: {}) });
      if (commitGate) await commitGate;
      if (commitResult) return commitResult;
      if (action === 'stash') return { ok: true, action, count: commits.filter(row => row.action === 'stash').length };
      if (cancelOnce && commits.length === 1) return { ok: false, canceled: true, errors: [] };
      if (failOnce && commits.length === 1) return { ok: false, errors: ['暂时失败'] };
      return { ok: true };
    }, cancel: async reason => { cancels++; cancelReasons.push(reason); } };
  if (windowRegionsDetailed !== undefined) selection.windowRegionsDetailed = async () => {
    detailPulls += 1;
    return typeof windowRegionsDetailed === 'function' ? windowRegionsDetailed() : windowRegionsDetailed;
  };
  if (windowRegionsBase !== undefined) selection.windowRegionsBase = async () => (
    typeof windowRegionsBase === 'function' ? windowRegionsBase() : windowRegionsBase);
  if (diagnostic) selection.diagnostic = async (event, fields) => { traces.push({ event, fields }); return true; };
  if (withRecognizeText) selection.recognizeText = async payload => { recognizePayloads.push(payload); return { text: '识别文字', language: 'zh-Hans-CN' }; };
  // 视口尺寸用 getter 暴露，测试可以改视口再触发 resize（真实窗口定型/屏幕重置）。
  const view = { width: viewport?.width ?? 1000, height: viewport?.height ?? 800 };
  // The renderer must not run the control detector on the input thread: any global call is a
  // failure and gets counted here.
  let controlDetectorCalls = 0;
  const workers = [];
  class FakeWorker {
    constructor(url) { this.url = url; this.messages = []; this.terminated = false; workers.push(this); }
    postMessage(data, transfer) { this.messages.push({ data, transfer }); }
    terminate() { this.terminated = true; }
  }
  const windowShim = { selection, localStorage, requestAnimationFrame: fn => queueMicrotask(fn), addEventListener: (type, fn) => windowListeners.set(type, fn) };
  const fetchStub = async url => {
    const isPreview = url.endsWith('/preview.rgba');
    if (frameResponse) return frameResponse(url, isPreview);
    if (!isPreview && sharpGate) await sharpGate;
    const w = isPreview ? Math.floor(pixelsFrame.width / 2) : pixelsFrame.width;
    const h = isPreview ? Math.floor(pixelsFrame.height / 2) : pixelsFrame.height;
    const bytes = new Uint8Array(w * h * 4);
    return { ok: true, body: { getReader: () => { let sent = false; return {
      read: async () => (sent ? { done: true } : ((sent = true), { done: false, value: bytes })) }; } } };
  };
  class ShimImageData { constructor(data, width, height) { this.data = data; this.width = width; this.height = height; } }
  vm.runInNewContext(fs.readFileSync(path.resolve(__dirname, '../renderer/selection.js'), 'utf8'),
    { document, window: windowShim, fetch: fetchStub, ImageData: ShimImageData,
      detectPanelRegions: visualDetector,
      detectControlRegions: (...args) => { controlDetectorCalls += 1; return typeof controlDetector === 'function' ? controlDetector(...args) : []; },
      Worker: (controlDetector || withControlWorker) ? FakeWorker : undefined,
      setTimeout: (fn, delay = 0) => visualTimers ? (visualTimers.push(fn), 0) : realSetTimeout(fn, delay),
      get innerWidth() { return view.width; }, get innerHeight() { return view.height; } });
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
  return { nodes, boxStyleWrites, commits, scrolls, traces, cancelReasons, editSources, editStates, records, videos, exits, previews, favorites, title: () => document.title, editorOptions: () => undefined, recognizePayloads, previewTokens, fullRequests, emitViewport, blur: () => windowListeners.get('blur')?.(), cursor: () => document.body.style.cursor, completeScroll: result => completeScroll(result), cancels: () => cancels, emit, drag, detailPulls: () => detailPulls,
    workers, canvases, canvasPutSizes, canvasPuts, controlDetectorCalls: () => controlDetectorCalls,
    // 主进程从编辑窗交回预览时推给本页的缩略图/输出尺寸（真实通道是 shot:editor-preview）。
    editorPreview: payload => { previews.push(payload); emitEditorPreview(payload); },
    resizeTo: (width, height) => { view.width = width; view.height = height; windowListeners.get('resize')?.(); },
    pagehide: () => windowListeners.get('pagehide')?.(),
    recordingEnded: () => windowShim.selectionRecordingEnded?.(),
    bodyClasses: () => [...document.body.classList.classes] };
}

function chunkedResponse(chunks) {
  return { ok: true, body: { getReader: () => { let i = 0; return { read: async () => (i < chunks.length ? { done: false, value: chunks[i++] } : { done: true }) }; } } };
}
function arrayBufferResponse(buffer) { return { ok: true, arrayBuffer: async () => buffer }; }
async function settle(n = 8) { for (let i = 0; i < n; i += 1) await tick(); }

test('选区录制入口样式一致且只提交矩形，不含音频选择', async () => {
  const html = fs.readFileSync(path.resolve(__dirname, '../renderer/selection.html'), 'utf8');
  const css = fs.readFileSync(path.resolve(__dirname, '../renderer/selection.css'), 'utf8');
  assert.doesNotMatch(html, /id="audio-(system|mic)"/);
  // 录制入口与其它工具条按钮同一套胶囊样式（图标 + 短字），不再单独一层边框色。
  assert.match(html, /<button id="record-gif"[^>]*><svg class="bar-ic"[^>]*><use href="#i-gif"\/><\/svg><span class="bar-lbl">GIF<\/span><\/button>/);
  assert.match(html, /<button id="record-video"[^>]*><svg class="bar-ic"[^>]*><use href="#i-video"\/><\/svg><span class="bar-lbl">视频<\/span><\/button>/);
  assert.doesNotMatch(css, /#actions #record-gif,#actions #record-video\{/, '录制按钮不另开一层边框色');
  const h = await harness(); h.drag(10, 20, 210, 220);
  await h.nodes['record-video'].click({preventDefault(){}});
  assert.deepEqual(Object.keys(h.videos[0]), ['rect']);
  assert.match(h.nodes.hint.textContent, /准备/);
  // 准备阶段工具条收起，选区框与蒙版留在屏幕上；主进程明确通知结束后再恢复工具条。
  assert.equal(h.nodes.actions.hidden, true);
  h.recordingEnded();
  assert.equal(h.nodes.actions.hidden, false);
  assert.equal(h.nodes.hint.textContent, '已退出录制，可以重新选择或再录一次');
});

test('视频启动错误去除 Electron IPC 外壳，保留阶段原因', async () => {
  const h = await harness({ videoError: "Error invoking remote method 'shot:video-begin': Error: 录制遮罩显示后物理校验失败" });
  h.drag(10, 20, 210, 220);
  await h.nodes['record-video'].click({ preventDefault() {} });
  assert.equal(h.nodes.hint.textContent, '视频录制未开始：录制遮罩显示后物理校验失败');
});

test('visual panel results preserve the visible click and only adopt on an eligible move', async () => {
  const frame={x:-100,y:0,width:1000,height:800}, timers=[];
  const h=await harness({windowFrame:frame,windowRegions:[{bounds:frame,client:frame}],visualTimers:timers,
    visualDetector:(_data,w,h)=>[{x:0,y:0,width:w/4,height:h}]});
  h.emit('pointermove',{clientX:100,clientY:200});
  assert.equal(h.nodes.box.style.width,'1000px');
  assert.equal(timers.length,1); timers[0]();
  h.emit('pointerdown',{clientX:100,clientY:200}); h.emit('pointerup',{clientX:100,clientY:200});
  assert.equal(h.nodes.box.style.width,'1000px');
  h.emit('contextmenu'); h.emit('pointermove',{clientX:100,clientY:200,shiftKey:true});
  assert.equal(h.nodes.box.hidden,true);
  h.emit('pointermove',{clientX:100,clientY:200});
  assert.equal(h.nodes.box.style.width,'250px');
  h.drag(100,200,140,260);
  assert.equal(h.nodes.box.style.width,'40px');
});

test('frozen-frame control rectangles join the candidate table and are adopted on an eligible move', async () => {
  const frame={x:0,y:0,width:1000,height:800}, timers=[];
  let panelSamples = 0, panelData;
  // The sample is the client area scaled to a 768 long edge: 384 sample pixels are 500 screen pixels.
  const h=await harness({windowFrame:frame,windowRegions:[{bounds:frame,client:frame}],visualTimers:timers,
    visualDetector:data=>{ panelSamples += 1; panelData = data; return []; },
    controlDetector:(_data,w,h)=>[{x:0,y:0,width:384,height:100}]});
  h.emit('pointermove',{clientX:150,clientY:60});
  assert.equal(h.nodes.box.style.width,'1000px','控件还没算出来时看到的是普通客户区');
  assert.equal(timers.length, 1, '面板与控件共用同一轮候选任务');
  // The control pass walks one window per tick; drain the queue before the user moves again.
  while (timers.length) timers.shift()();
  assert.equal(h.workers.length, 1);
  const worker = h.workers[0], [{data, transfer}] = worker.messages;
  assert.equal(transfer[0], data.buffer);
  assert.equal(panelSamples, 1, '每候选只采样一次，面板检测读同一份样本');
  assert.equal(h.canvases.length, 1, '同一候选只创建一块样本画布');
  assert.equal(data.buffer, panelData.buffer, '面板检测后把同一缓冲转移给 worker，不重采样也不缓存像素');
  assert.equal(h.controlDetectorCalls(), 0);
  worker.onmessage({data:{id:data.id,boxes:[{x:0,y:0,width:384,height:100}]}});
  h.emit('pointerdown',{clientX:150,clientY:60}); h.emit('pointerup',{clientX:150,clientY:60});
  assert.equal(h.nodes.box.style.width,'1000px','没有移动的点击仍固定看得见的那块');
  h.emit('contextmenu'); h.emit('pointermove',{clientX:150,clientY:60});
  assert.equal(h.nodes.box.style.width,'500px','新的移动才采用控件矩形');
  h.emit('pointermove',{clientX:150,clientY:60,shiftKey:true});
  assert.equal(h.nodes.box.hidden,true,'Shift 手动时不采用自动候选');
});

test('候选为空时不新建 worker，也不采样', async () => {
  const frame={x:0,y:0,width:1000,height:800}, timers=[];
  const h=await harness({windowFrame:frame,windowRegions:[],visualTimers:timers,
    visualDetector:()=>[], controlDetector:()=>[{x:0,y:0,width:384,height:100}]});
  assert.equal(timers.length, 1);
  while (timers.length) timers.shift()();
  assert.equal(h.workers.length, 0, '没有候选就不创建 worker');
  assert.equal(h.canvases.length, 0, '没有候选就不采样');
  assert.equal(h.controlDetectorCalls(), 0);
});

test('面板检测失败不影响控件采样与降级', async () => {
  const frame={x:0,y:0,width:1000,height:800}, timers=[];
  const h=await harness({windowFrame:frame,windowRegions:[{bounds:frame,client:frame}],visualTimers:timers,
    visualDetector:()=>{ throw new Error('面板检测失败'); },
    controlDetector:()=>[{x:0,y:0,width:384,height:100}]});
  while (timers.length) timers.shift()();
  assert.equal(h.workers.length, 1);
  const worker = h.workers[0], [{data}] = worker.messages;
  assert.equal(data.width, 768);
  worker.onmessage({data:{id:data.id,boxes:[{x:0,y:0,width:384,height:100}]}});
  h.emit('pointermove',{clientX:150,clientY:60});
  assert.equal(h.nodes.box.style.width,'500px','面板检测失败后控件候选仍可被采用');
});

test('面板上的弹层：悬停弹层选弹层、弹层外仍选面板，迟到结果不改静态点击与手动框选', async () => {
  // A file panel with a popup on top of it, sampled the way the page samples a window client.
  const client = { x: 0, y: 0, width: 900, height: 600 };
  const fixture = panelWithPopupFixture(client.width, client.height);
  const sample = boundedSample(fixture.data, client.width, client.height);
  // The real detector decides what the popup looks like; the worker only carries the result.
  const boxes = detectControlRegions(sample.data, sample.w, sample.h);
  const popupSample = { x: fixture.popup.x * sample.scale, y: fixture.popup.y * sample.scale,
    width: fixture.popup.width * sample.scale, height: fixture.popup.height * sample.scale };
  const popupBox = boxes.find(box => overlapArea(box, popupSample) >= 0.6 * popupSample.width * popupSample.height);
  assert.ok(popupBox, '夹具必须能被检测器认出一个弹层矩形');
  assert.ok(boxes.length <= 8, `夹具的矩形要少（现在 ${boxes.length} 个）`);

  const timers = [];
  const h = await harness({ viewport: { width: client.width, height: client.height }, windowFrame: client,
    windowRegions: [{ bounds: client, client }], visualTimers: timers, withControlWorker: true });
  while (timers.length) timers.shift()();               // the control pass runs on a timer
  assert.equal(h.workers.length, 1, '必须只有一个 worker');
  const worker = h.workers[0], [{ data }] = worker.messages;
  const canvas = h.canvases.at(-1);
  assert.deepEqual([data.width, data.height], [sample.w, sample.h], '页面取的样本尺寸与夹具一致');
  assert.deepEqual([canvas.width, canvas.height], [0, 0], '样本画布读完立即释放');

  // The result arrives late: it is queued, not applied.
  worker.onmessage({ data: { id: data.id, boxes } });
  const popup = fixture.popup;
  const inside = { clientX: popup.x + popup.width / 2, clientY: popup.y + popup.height / 2 };
  const outside = { clientX: 40, clientY: 560 };            // still inside the panel, outside the popup

  // A click without a move keeps the visible fallback: the queued popup must not take it over.
  h.emit('pointerdown', inside); h.emit('pointerup', inside);
  assert.equal(h.nodes.box.style.width, `${client.width}px`, '没有移动的点击仍固定整个面板');

  h.emit('contextmenu');                                   // reset the selection again
  h.emit('pointermove', { ...inside, shiftKey: true });     // manual mode must not adopt the popup
  assert.equal(h.nodes.box.hidden, true, 'Shift 手动时不采用弹层');

  h.emit('contextmenu');
  h.emit('pointermove', inside);                           // a fresh move adopts the queued result
  // The popup rectangle comes back from the sample, so its edges can sit a few pixels off.
  const near = (value, expected, tolerance = 12) => assert.ok(Math.abs(value - expected) <= tolerance,
    `${value} 应接近 ${expected}`);
  near(parseInt(h.nodes.box.style.width, 10), popup.width, 12);
  near(parseInt(h.nodes.box.style.height, 10), popup.height, 12);
  near(parseInt(h.nodes.box.style.left, 10), popup.x, 12);
  near(parseInt(h.nodes.box.style.top, 10), popup.y, 12);

  h.emit('pointermove', outside);                          // outside the popup the panel stays
  assert.equal(h.nodes.box.style.width, `${client.width}px`, '弹层之外仍然是整个面板');
});

const smartFrame = {x:-1200,y:-200,width:1500,height:1200};
const smartRows = [{bounds:{x:-1050,y:-50,width:900,height:900},client:{x:-1020,y:10,width:840,height:810}},
  {bounds:smartFrame,client:null}];
test('智能选区按遮挡选顶窗客户区，负原点分数投影，点击只固定', async () => {
  const h = await harness({windowFrame:smartFrame,windowRegions:smartRows});
  h.emit('pointermove',{clientX:200,clientY:200});
  assert.equal(h.nodes.actions.hidden,true);
  await h.emit('keydown',{key:'Enter'}); assert.equal(h.commits.length,0);
  h.emit('pointerdown',{clientX:200,clientY:200}); h.emit('pointerup',{clientX:200,clientY:200});
  assert.equal(h.nodes.actions.hidden,false); assert.equal(h.nodes.box.style.left,'120px');
  assert.equal(h.nodes.box.style.width,'560px'); assert.equal(h.commits.length,0);
});
test('智能选区首次按下命中、标题栏整窗、最终松手超阈值手动接管', async () => {
  const h = await harness({windowFrame:smartFrame,windowRegions:smartRows});
  h.emit('pointerdown',{clientX:200,clientY:110});h.emit('pointerup',{clientX:200,clientY:110});
  assert.equal(h.nodes.box.style.left,'100px');assert.equal(h.nodes.box.style.width,'600px');
  h.emit('contextmenu');
  h.emit('pointerdown',{clientX:200,clientY:200});h.emit('pointerup',{clientX:210,clientY:220});
  assert.equal(h.nodes.box.style.width,'10px');assert.equal(h.nodes.box.style.height,'20px');
});
test('智能选区Shift手动、错误指针与取消迟到松手均不能固定', async () => {
  for (const stop of ['pointercancel','lostpointercapture','blur']) {
    const h = await harness({windowFrame:smartFrame,windowRegions:smartRows});
    h.emit('pointerdown',{clientX:200,clientY:200});
    h.emit('pointerup',{pointerId:2,clientX:200,clientY:200});assert.equal(h.nodes.actions.hidden,true);
    if(stop==='blur') h.blur(); else h.emit(stop);
    h.emit('pointerup',{clientX:200,clientY:200});assert.equal(h.nodes.actions.hidden,true);
  }
  const h = await harness({windowFrame:smartFrame,windowRegions:smartRows});
  h.emit('pointerdown',{shiftKey:true,clientX:200,clientY:200});h.emit('pointerup',{clientX:220,clientY:240});
  assert.equal(h.nodes.box.style.width,'20px');
});
test('智能选区遮挡不穿透、夹frame且保留分数，resize后按实际视口重投影', async () => {
  const frame={x:-100,y:-50,width:303,height:203};
  const rows=[{bounds:{x:-120,y:-70,width:121,height:141},client:{x:-80,y:-20,width:60,height:60}},
    {bounds:frame,client:{x:-100,y:-50,width:303,height:203}}];
  const h=await harness({viewport:{width:200,height:100},windowFrame:frame,windowRegions:rows});
  h.emit('pointermove',{clientX:2,clientY:2});
  assert.equal(h.nodes.box.style.width,`${101*200/303}px`);assert.equal(h.nodes.actions.hidden,true);
  h.resizeTo(400,200);assert.equal(h.nodes.box.hidden,true);
  h.emit('pointermove',{clientX:2,clientY:2});assert.equal(h.nodes.box.style.width,`${101*400/303}px`);
  h.emit('contextmenu');assert.equal(h.cancels(),1,'未固定悬停直接退出');
});
test('智能选区越阈值后回到起点也不恢复候选，已有框移动优先', async () => {
  const h=await harness({windowFrame:smartFrame,windowRegions:smartRows});
  h.emit('pointerdown',{clientX:200,clientY:200});h.emit('pointermove',{clientX:210,clientY:220});h.emit('pointerup',{clientX:202,clientY:202});
  assert.equal(h.nodes.box.style.width,'2px');
  h.emit('contextmenu');
  h.emit('pointerdown',{clientX:200,clientY:200});h.emit('pointerup',{clientX:200,clientY:200});
  h.drag(300,300,310,310);assert.equal(h.nodes.box.style.left,'130px');assert.equal(h.nodes.box.style.width,'560px');
  assert.equal(h.commits.length,0);
});
test('本应用窗口参与遮挡：父页全屏时挡住下层客户区，挡窗外仍可选别的窗', async () => {
  const h=await harness({windowFrame:smartFrame,windowRegions:[
    {blocked:true,bounds:smartFrame,client:null},
    {bounds:{x:-1050,y:-50,width:900,height:900},client:{x:-1020,y:10,width:840,height:810}}]});
  h.emit('pointermove',{clientX:200,clientY:200});
  assert.equal(h.nodes.box.hidden,true,'被本应用窗口挡住时不得穿透选到下层');
  assert.equal(h.nodes.actions.hidden,true);
  h.emit('pointerdown',{clientX:200,clientY:200});h.emit('pointerup',{clientX:200,clientY:200});
  assert.equal(h.nodes.actions.hidden,true,'被挡住时点击也不能固定');
  assert.equal(h.commits.length,0);
});
test('本应用窗口只在自身范围内挡路，范围外仍能选别的窗口，清框后恢复', async () => {
  const blocked={blocked:true,bounds:{x:-1200,y:-200,width:300,height:300},client:null};
  const h=await harness({windowFrame:smartFrame,windowRegions:[
    blocked,
    {bounds:{x:-1050,y:-50,width:900,height:900},client:{x:-1020,y:10,width:840,height:810}}]});
  h.emit('pointermove',{clientX:200,clientY:600});
  assert.equal(h.nodes.box.hidden,false,'挡窗外仍应命中下面的窗口');
  h.emit('pointerdown',{clientX:200,clientY:600});h.emit('pointerup',{clientX:200,clientY:600});
  assert.equal(h.nodes.actions.hidden,false);
  h.emit('contextmenu');assert.equal(h.nodes.box.hidden,true,'清框后回到无候选状态');
  h.emit('pointermove',{clientX:200,clientY:600});
  assert.equal(h.nodes.box.hidden,false,'清框后候选识别恢复正常');
});
test('desktop候选同样投影，跨屏固定仍禁长截和GIF', async () => {
  const h = await harness({mode:'desktop',frame:{width:1500,height:1200},screens:[{x:0,y:0,width:750,height:1200},{x:750,y:0,width:750,height:1200}],windowFrame:smartFrame,windowRegions:[{bounds:smartFrame,client:null}]});
  h.emit('pointerdown',{clientX:200,clientY:200});h.emit('pointerup',{clientX:200,clientY:200});
  assert.equal(h.nodes.box.style.width,'1000px');assert.equal(h.nodes['record-gif'].disabled,true);
  await h.emit('wheel',{deltaY:100,clientX:200,clientY:200});assert.equal(h.scrolls.length,0);
});
const hoverHint = '自动选区 · 点击固定 · 拖动重选 · Shift 手动 · Esc 退出';
const fullScreenRows = [{bounds:smartFrame,client:null}];
test('hover预览保留蒙版并给出明确提示，全屏候选也必须有可见框线', async () => {
  const h = await harness({windowFrame:smartFrame,windowRegions:fullScreenRows});
  h.emit('pointermove',{clientX:200,clientY:200});
  assert.equal(h.nodes.veil.hidden,false,'预览时必须保留蒙版，不能只剩屏外阴影');
  assert.equal(h.nodes.box.hidden,false,'预览框必须可见');
  assert.equal(h.nodes.hint.textContent,hoverHint);
  assert.ok(h.bodyClasses().includes('window-hover'),'预览态要能被样式区分');
});
test('迟到基准窗口表：ready 后再整表拉回，下一次 pointermove 才采用', async () => {
  const frame={x:0,y:0,width:1000,height:800};
  const base=[{bounds:frame,client:frame}];
  const h=await harness({mode:'desktop', frame, screens:[{x:0,y:0,width:1000,height:800}],
    windowFrame:frame, windowRegions:[], windowRegionsPending:true, windowRegionsBase:base});
  await tick();
  h.emit('pointermove',{clientX:120,clientY:120});
  assert.equal(h.nodes.box.hidden,false);
  assert.equal(h.nodes.box.style.width,'1000px','晚到的基准表让点选窗口生效');
});

test('迟到detail不改当前hover；无移动的pointerdown/up仍固定可见的fallback', async () => {
  const frame={x:0,y:0,width:1000,height:800}, base=[{bounds:frame,client:frame}];
  const patch=[{index:0,bounds:frame,client:frame,regions:[{x:100,y:100,width:40,height:40}]}];
  let resolveDetail;
  const pending=new Promise(resolve=>{resolveDetail=resolve;});
  const h=await harness({windowFrame:frame,windowRegions:base,windowRegionsDetailed:()=>pending});
  h.emit('pointermove',{clientX:120,clientY:120});
  assert.equal(h.nodes.box.style.width,'1000px','可见的是fallback');
  resolveDetail(patch); await tick();
  assert.equal(h.nodes.box.style.width,'1000px','迟到detail不改当前hover');
  // 没有再移动就按下：必须固定用户看到的那块，而不是静默改成detail矩形。
  h.emit('pointerdown',{clientX:120,clientY:120});
  h.emit('pointerup',{clientX:120,clientY:120});
  assert.equal(h.nodes.box.style.width,'1000px','无移动的点击固定可见的fallback');
  h.emit('contextmenu'); h.emit('pointermove',{clientX:120,clientY:120});
  assert.equal(h.nodes.box.style.width,'40px','之后的新移动才采用detail矩形');
});

test('ready后detail只更新候选表，不改当前静态hover；新pointermove才使用细节矩形', async () => {
  const frame={x:0,y:0,width:1000,height:800}, base=[{bounds:frame,client:frame}];
  const patch=[{index:0,bounds:frame,client:frame,regions:[{x:100,y:100,width:40,height:40}]}];
  let resolveDetail;
  const pending=new Promise(resolve=>{resolveDetail=resolve;});
  const h=await harness({windowFrame:frame,windowRegions:base,windowRegionsDetailed:()=>pending});
  assert.equal(h.detailPulls(),1,'在ready之后只拉取一次');
  h.emit('pointermove',{clientX:120,clientY:120});
  assert.equal(h.nodes.box.style.width,'1000px','fallback当前hover');
  resolveDetail(patch); await tick();
  assert.equal(h.nodes.box.style.width,'1000px','迟到数据不能重绘/改写静态hover');
  h.emit('pointermove',{clientX:120,clientY:120});
  assert.equal(h.nodes.box.style.width,'40px','只有新的pointermove才使用细节行');
});

test('pressed、Shift、blur与locked期间细节只入表，不接管当前手势或手动选择', async () => {
  const frame={x:0,y:0,width:1000,height:800}, base=[{bounds:frame,client:frame}];
  const patch=[{index:0,bounds:frame,client:frame,regions:[{x:100,y:100,width:40,height:40}]}];
  const pendingDetail=() => { let resolve; const promise=new Promise(r=>{resolve=r;}); return {promise,resolve}; };
  const pressedData=pendingDetail();
  const pressed=await harness({windowFrame:frame,windowRegions:base,windowRegionsDetailed:()=>pressedData.promise});
  pressed.emit('pointerdown',{clientX:120,clientY:120});
  pressedData.resolve(patch); await tick();
  pressed.emit('pointerup',{clientX:120,clientY:120});
  assert.equal(pressed.nodes.box.style.width,'1000px','按下时命中的fallback仍固定');
  pressed.emit('contextmenu'); pressed.emit('pointermove',{clientX:120,clientY:120});
  assert.equal(pressed.nodes.box.style.width,'40px','清框后的新移动才看见细节');

  const shiftData=pendingDetail();
  const shift=await harness({windowFrame:frame,windowRegions:base,windowRegionsDetailed:()=>shiftData.promise});
  shift.emit('pointermove',{clientX:120,clientY:120}); shift.emit('keydown',{key:'Shift'});
  shiftData.resolve(patch); await tick();
  assert.equal(shift.nodes.box.hidden,true,'按住Shift时不恢复自动hover');
  assert.equal(shift.nodes.hint.textContent,'Shift 手动框选');
  shift.emit('pointermove',{clientX:120,clientY:120,shiftKey:true});
  assert.equal(shift.nodes.box.hidden,true,'Shift手动移动仍不采用自动细节');
  shift.emit('keyup',{key:'Shift'}); shift.emit('pointermove',{clientX:120,clientY:120});
  assert.equal(shift.nodes.box.style.width,'40px','Shift释放后的新移动才用细节');

  const blurData=pendingDetail();
  const blurred=await harness({windowFrame:frame,windowRegions:base,windowRegionsDetailed:()=>blurData.promise});
  blurred.emit('pointermove',{clientX:120,clientY:120}); blurred.blur();
  blurData.resolve(patch); await tick();
  assert.equal(blurred.nodes.box.hidden,true,'blur取消预览后，迟到细节不重新绘制');
  blurred.emit('pointermove',{clientX:120,clientY:120});
  assert.equal(blurred.nodes.box.style.width,'40px','重新交互后的新移动才使用已接收的细节');

  let releaseEdit;
  const editGate=new Promise(resolve=>{releaseEdit=resolve;});
  const lockData=pendingDetail();
  const locked=await harness({windowFrame:frame,windowRegions:base,windowRegionsDetailed:()=>lockData.promise,editSourceGate:editGate});
  locked.emit('pointerdown',{clientX:120,clientY:120}); locked.emit('pointerup',{clientX:120,clientY:120});
  const opening=locked.nodes.edit.click(); await tick();
  assert.equal(locked.nodes.save.disabled,true,'编辑来源等待时页面保持locked');
  lockData.resolve(patch); await tick();
  assert.equal(locked.nodes.box.style.width,'1000px','locked期间细节不改固定框');
  assert.equal(locked.nodes.save.disabled,true,'细节回包不解除编辑锁');
  releaseEdit({token:'edit-owned',width:100,height:80}); await opening;
});

test('预览提示在无命中、Shift与取消后复位，固定后改回原提示', async () => {
  const h = await harness({windowFrame:smartFrame,windowRegions:[smartRows[0]]});
  const initial = h.nodes.hint.textContent;
  h.emit('pointermove',{clientX:200,clientY:200});
  assert.equal(h.nodes.hint.textContent,hoverHint);
  h.emit('pointermove',{clientX:200,clientY:750});
  assert.equal(h.nodes.hint.textContent,initial,'没有命中候选时复位提示');
  h.emit('pointermove',{clientX:200,clientY:200});
  h.emit('keydown',{key:'Shift'});
  assert.equal(h.nodes.hint.textContent,'Shift 手动框选','Shift 自己的提示保持');
  h.emit('pointermove',{clientX:200,clientY:200,shiftKey:true});
  assert.equal(h.nodes.hint.textContent,'Shift 手动框选','按住 Shift 移动时也保持手动提示');
  assert.equal(h.nodes.veil.hidden,false);
  h.emit('keyup',{key:'Shift'});
  h.emit('pointermove',{clientX:200,clientY:200});
  h.emit('pointercancel');
  assert.equal(h.nodes.hint.textContent,initial,'取消预览后复位提示');
  h.emit('pointermove',{clientX:200,clientY:200});
  h.emit('pointerdown',{clientX:200,clientY:200});h.emit('pointerup',{clientX:200,clientY:200});
  assert.ok(h.nodes.hint.textContent.includes('回车复制并退出'),'固定后沿用原提示');
  assert.equal(h.nodes.hint.textContent.includes(hoverHint),false);
});
test('超过3px转手动后回到原遮罩路径，预览态样式标记同时撤掉', async () => {
  const h = await harness({windowFrame:smartFrame,windowRegions:fullScreenRows});
  h.emit('pointerdown',{clientX:200,clientY:200});
  assert.equal(h.nodes.veil.hidden,false,'候选待定态保留蒙版');
  assert.ok(h.bodyClasses().includes('window-hover'),'候选待定态用内侧描边');
  h.emit('pointermove',{clientX:210,clientY:220});
  assert.equal(h.bodyClasses().includes('window-hover'),false,'转手动后不再使用预览描边');
  assert.equal(h.nodes.veil.hidden,true,'转手动后继续原来的遮罩路径');
});
test('候选按住后直接松手固定，以及按住时按Shift，都回到旧的遮罩路径', async () => {
  const fixed = await harness({windowFrame:smartFrame,windowRegions:fullScreenRows});
  fixed.emit('pointerdown',{clientX:200,clientY:200});
  assert.equal(fixed.nodes.veil.hidden,false);
  fixed.emit('pointerup',{clientX:200,clientY:200});
  assert.equal(fixed.nodes.veil.hidden,true,'固定后沿用旧遮罩路径');
  assert.equal(fixed.bodyClasses().includes('window-hover'),false);
  assert.ok(fixed.nodes.hint.textContent.includes('回车复制并退出'));
  const shift = await harness({windowFrame:smartFrame,windowRegions:fullScreenRows});
  shift.emit('pointerdown',{clientX:200,clientY:200});
  shift.emit('keydown',{key:'Shift'});
  assert.equal(shift.nodes.veil.hidden,true,'按住时按Shift转手动，回到旧遮罩路径');
  assert.equal(shift.bodyClasses().includes('window-hover'),false);
  shift.emit('pointermove',{clientX:220,clientY:240});
  shift.emit('pointerup',{clientX:220,clientY:240});
  assert.equal(shift.nodes.box.style.width,'20px','转手动后按原起点拖框');
});
test('hover预览样式契约：保留蒙版时用内侧描边代替屏外阴影，并继续隐藏手柄', () => {
  const css = fs.readFileSync(path.join(__dirname, '../renderer/selection.css'), 'utf8');
  assert.match(css, /body\.window-hover #box\{box-shadow:none/);
  assert.match(css, /body\.window-hover #box\{[^}]*outline:2px solid #b5d9c4/);
  assert.match(css, /body\.window-hover #box\{[^}]*outline-offset:-3px/);
  assert.match(css, /body\.window-hover #box \.handle\{display:none\}/);
});
test('元素区域优先于客户区：命中最小矩形，点击固定到该元素', async () => {
  const frame={x:0,y:0,width:1000,height:800};
  const rows=[{bounds:frame,client:{x:0,y:0,width:1000,height:800},
    regions:[{x:100,y:100,width:200,height:50},{x:140,y:110,width:40,height:20}]}];
  const h=await harness({windowFrame:frame,windowRegions:rows});
  h.emit('pointermove',{clientX:150,clientY:115});
  assert.equal(h.nodes.box.style.left,'140px');
  assert.equal(h.nodes.box.style.top,'110px');
  assert.equal(h.nodes.box.style.width,'40px');
  assert.equal(h.nodes.box.style.height,'20px');
  h.emit('pointerdown',{clientX:150,clientY:115});h.emit('pointerup',{clientX:150,clientY:115});
  assert.equal(h.nodes.box.style.width,'40px','点击固定到元素本身');
  assert.equal(h.commits.length,0);
});
test('顶层窗口没有命中元素时不落到后窗子元素', async () => {
  const frame={x:0,y:0,width:1000,height:800};
  const rows=[
    {bounds:{x:0,y:0,width:600,height:400},client:{x:0,y:0,width:600,height:400},regions:[{x:10,y:10,width:50,height:50}]},
    {bounds:frame,client:{x:0,y:0,width:1000,height:800},regions:[{x:100,y:100,width:200,height:50}]}];
  const h=await harness({windowFrame:frame,windowRegions:rows});
  h.emit('pointermove',{clientX:300,clientY:300});
  assert.equal(h.nodes.box.style.width,'600px','只认最上层的客户区，不穿透到后窗元素');
  assert.equal(h.nodes.box.style.height,'400px');
});
test('没有元素区域时保持原客户区行为', async () => {
  const frame={x:0,y:0,width:1000,height:800};
  const rows=[{bounds:frame,client:{x:0,y:0,width:900,height:700}}];
  const h=await harness({windowFrame:frame,windowRegions:rows});
  h.emit('pointermove',{clientX:300,clientY:300});
  assert.equal(h.nodes.box.style.width,'900px');
  assert.equal(h.nodes.box.style.height,'700px');
});
test('固定顶底栏、横线与更多菜单均已从页面撤除，普通框选长截提示的选择器仍生效', () => {
  const html = fs.readFileSync(path.join(__dirname, '../renderer/selection.html'), 'utf8');
  const css = fs.readFileSync(path.join(__dirname, '../renderer/selection.css'), 'utf8');
  for (const id of ['selection-more', 'selection-more-toggle', 'fixed-bands', 'confirm-bands', 'scroll-guides', 'content-top', 'content-bottom']) {
    assert.equal(html.includes(`id="${id}"`), false, id);
  }
  assert.equal(/selection-more|fixed-bands|confirm-bands|scroll-guide|content-top|content-bottom/.test(css), false);
  // 横线 DOM 删掉后，:has(#scroll-guides[hidden]) 永远不成立，必须改选择器否则普通框选看不到长截图提示。
  const rules = css.split('\n').filter(line => line.includes('#long-capture-tip{display:block}'));
  assert.equal(rules.length, 1);
  assert.ok(rules[0].startsWith('body:has(#box:not([hidden])):has(#actions:not([hidden]))'));
  assert.equal(rules[0].includes('scroll-guides'), false);
});
test('普通框选滚轮直接开启长截图，只传选区、不传手动正文范围', async () => {
  const h = await harness(); h.drag(100, 100, 500, 700);
  await h.emit('wheel', { deltaY: 100, clientX: 300, clientY: 300 });
  assert.equal(h.scrolls.length, 1);
  assert.deepEqual(JSON.parse(JSON.stringify(h.scrolls[0])), { x: 100, y: 100, width: 400, height: 600 });
});
test('长截图启动被拒后仍是普通空白框选，不要求确认范围也不残留横线', async () => {
  const h = await harness({ scrollFails: true }); h.drag(100, 100, 500, 700);
  await h.emit('wheel', { deltaY: 100, clientX: 300, clientY: 300 });
  assert.match(h.nodes.hint.textContent, /预检失败/);
  assert.equal(h.nodes.copy.disabled, false);
  await h.emit('wheel', { deltaY: 100, clientX: 300, clientY: 300 });
  assert.equal(h.scrolls.length, 2);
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

test('选区页初始化各步耗时就绪后一次性上报，只有数字字段', async () => {
  const h = await harness({ diagnostic: true });
  const row = h.traces.find(x => x.event === 'selection-timing');
  assert.ok(row);
  assert.equal(typeof row.fields.initMs, 'number');
  assert.equal(typeof row.fields.readyMs, 'number');
  assert.equal(typeof row.fields.totalMs, 'number');
  assert.doesNotMatch(JSON.stringify(row), /dataUrl|fingerprint/);
});
test('大帧先用半分辨率预览亮窗，高清整帧在后台换上，像素尺寸不受预览影响', async () => {
  let releaseSharp;
  const sharpGate = new Promise(resolve => { releaseSharp = resolve; });
  const h = await harness({ diagnostic: true, pixelsFrame: { width: 40, height: 30 }, sharpGate });
  // 亮窗时只用 1/4 大小的预览图，不等高清。
  assert.deepEqual(h.canvasPutSizes, [[20, 15]]);
  assert.ok(h.traces.find(x => x.event === 'selection-timing'));
  assert.equal(h.traces.find(x => x.event === 'selection-sharp'), undefined, '高清还没回来时不报完成');
  // 尺寸提示按冻结帧的真实像素算，不因画布只有一半大而缩半。
  h.drag(100, 100, 400, 300);
  assert.match(h.nodes.hint.textContent, /12 × 8 像素/);
  releaseSharp();
  await tick(); await tick(); await tick();
  assert.deepEqual(h.canvasPutSizes, [[20, 15], [40, 30]]);
  const sharp = h.traces.find(x => x.event === 'selection-sharp');
  assert.ok(sharp && typeof sharp.fields.totalMs === 'number');
  assert.equal(h.nodes['desktop-canvas'].width, 40);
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
test('带修饰键的回车不算复制：Ctrl/⌘/Shift/Alt+回车都不提交', async () => {
  const h = await harness();
  h.drag(10, 20, 100, 100);
  for (const modifier of [{ ctrlKey: true }, { metaKey: true }, { shiftKey: true }, { altKey: true }]) {
    h.emit('keydown', { key: 'Enter', ...modifier });
  }
  assert.equal(h.commits.length, 0, '修饰键 + 回车不能当成确认复制');
  h.emit('keydown', { key: 'Enter' });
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
test('长图原图预览里复制：提交一开始就把“正在复制…”同步到 viewer-status，并禁用按钮', async () => {
  let release; const gate = new Promise(resolve => { release = resolve; });
  const h = await harness({ commitGate: gate });
  h.drag(10, 20, 300, 200);
  await h.completeScroll({ ok: true, token: 'long-token', width: 751, height: 6766, preview: 'thumbnail' });
  h.emit('pointerdown', { clientX: 100, clientY: 100 }); await tick();
  assert.equal(h.nodes['image-viewer'].hidden, false, '前置：原图预览已打开');
  assert.doesNotMatch(h.nodes['viewer-status'].textContent, /正在复制/);
  const clicking = h.nodes.copy.click();
  await tick();
  assert.equal(h.nodes.hint.textContent, '正在复制…');
  assert.equal(h.nodes['viewer-status'].textContent, '正在复制…', '用户正在看的原图预览必须同步“正在复制…”');
  assert.equal(h.nodes.copy.disabled, true);
  assert.equal(h.nodes.save.disabled, true);
  assert.equal(h.nodes['save-as'].disabled, true);
  release(); await clicking;
  assert.equal(h.commits.length, 1);
  assert.equal(h.commits[0].action, 'copy');
});
test('未编辑长图隐藏重新框选，右键走前端确认并保留，失焦不清图不复制', async () => {
  const h = await harness({ diagnostic: true, exitKept: true });
  h.drag(10, 20, 300, 200);
  await h.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'data:test' });
  assert.equal(h.nodes.retake.hidden, true, '未编辑长图不再露出重新框选');
  assert.match(h.nodes.hint.textContent, /点击放大 · 右键重框/);
  h.blur(); assert.equal(h.nodes['long-preview'].hidden, false); assert.equal(h.cancels(), 0); assert.equal(h.commits.length, 0);
  h.emit('contextmenu', { button: 2, detail: 1, target: h.nodes['long-preview'] });
  assert.equal(h.nodes['rebox-confirm'].hidden, false, '长图右键先弹前端确认');
  assert.equal(h.nodes['rebox-confirm-keep'].focused, true, '默认聚焦保留长图');
  assert.equal(h.exits.length, 0, '右键不再申请退出确认'); assert.equal(h.cancels(), 0);
  assert.equal(h.nodes['long-preview'].hidden, false, '确认期间不丢长图');
  h.nodes['rebox-confirm-discard'].click();
  assert.equal(h.nodes['rebox-confirm'].hidden, true);
  assert.equal(h.nodes['long-preview'].hidden, true, '确认放弃后才重框');
  const row = h.traces.find(x => x.event === 'selection-dismiss');
  assert.equal(row.fields.dismissSource, 'retake'); assert.equal(row.fields.hasLongImage, true); assert.equal(row.fields.accepted, true);
  assert.equal(h.cancels(), 0);
});
test('缩略图 Esc 走同一退出确认，不再直接取消也不触发复制',async()=>{
 const h=await harness({exitKept:true});h.drag(10,20,300,200);await h.completeScroll({ok:true,token:'long-token',width:580,height:1800,preview:'data:test'});
 h.emit('keydown',{key:'Escape'});await tick();
 assert.deepEqual(h.exits,[{token:'long-token',source:'escape-key'}]);
 assert.equal(h.cancels(),0,'确认前不发 shot:cancel');assert.equal(h.commits.length,0);
 assert.equal(h.nodes['long-preview'].hidden,false,'保留后成图预览还在');
});

// —— 成图退出：右键 / Esc 都先申请一次带确认的退出，保留时什么都不丢 ——
test('成图退出确认失败只报错，成图保留且可继续输出',async()=>{
 const h=await harness({exitFails:true});h.drag(10,20,300,200);
 await h.completeScroll({ok:true,token:'long-token',width:580,height:1800,preview:'data:test'});
 h.emit('keydown',{key:'Escape'});await tick();
 assert.equal(h.exits.length,1);assert.equal(h.cancels(),0);assert.equal(h.commits.length,0);
 assert.match(h.nodes.hint.textContent,/退出没能确认/);assert.match(h.nodes.hint.textContent,/仍保留/);
 assert.equal(h.nodes.copy.disabled,false,'失败也解锁');
 await h.nodes.copy.click();assert.equal(h.commits[0].longToken,'long-token');
});
test('编辑稿（已回到预览）右键也走确认，不丢草稿也不重新框选',async()=>{
 const h=await harness({exitKept:true});h.drag(10,20,300,200);await h.nodes.edit.click();
 h.editorPreview({token:'edit-owned',thumbnail:'data:image/png;base64,edited-thumbnail',outputSize:{width:300,height:200}});
 h.emit('contextmenu');await tick();
 assert.deepEqual(h.exits,[{token:'edit-owned',source:'context-menu'}]);
 assert.equal(h.cancels(),0);assert.equal(h.commits.length,0);
 assert.equal(h.nodes['long-preview'].hidden,false,'编辑保留的缩略图还在');
 assert.equal(h.editStates.filter(x=>x.action==='discard').length,0,'不丢会话也不释放编辑');
 await h.nodes.copy.click();assert.equal(h.commits.length,1,'保留后仍可保存当前标注');
});
test('退出确认期间锁住按钮与手势：不重弹、不重框、不提交、不重开编辑',async()=>{
 let release;const gate=new Promise(resolve=>{release=resolve;});
 const h=await harness({exitKept:true,exitGate:gate});h.drag(10,20,300,200);
 await h.completeScroll({ok:true,token:'long-token',width:580,height:1800,preview:'data:test'});
 h.emit('keydown',{key:'Escape'});
 const hint=h.nodes.hint.textContent;
 assert.equal(h.nodes.copy.disabled,true);assert.equal(h.nodes.save.disabled,true);assert.equal(h.nodes.edit.disabled,true);
 h.emit('contextmenu');h.emit('keydown',{key:'Escape'});
 assert.equal(h.exits.length,1,'确认中的右键/Esc 不重复申请');
 assert.equal(h.nodes['rebox-confirm'].hidden,true,'退出确认中右键不弹重框确认');
 h.drag(30,40,200,300);assert.equal(h.nodes.box.hidden,true,'确认中不能重新框选');
 await h.nodes.copy.click();await h.nodes.edit.click();assert.equal(h.commits.length,0);assert.equal(h.editSources.length,0);
 release();await tick();await tick();
 assert.equal(h.nodes.copy.disabled,false,'结果回来解锁');assert.equal(h.nodes.edit.disabled,false);
 assert.notEqual(h.nodes.hint.textContent,hint,'保留后会给一句保留提示');
 assert.match(h.nodes.hint.textContent,/已保留长图/);
 await h.nodes.copy.click();assert.equal(h.commits.length,1);assert.equal(h.commits[0].rect.width,290);
});
test('原图预览里的 Esc 仍只关预览，关掉后再次 Esc 才申请退出',async()=>{
 const h=await harness({exitKept:true});h.drag(10,20,300,200);
 await h.completeScroll({ok:true,token:'long-token',width:580,height:1800,preview:'data:test'});
 h.emit('pointerdown',{clientX:100,clientY:100});await tick();
 assert.equal(h.nodes['image-viewer'].hidden,false);
 h.emit('keydown',{key:'Escape'});
 assert.equal(h.nodes['image-viewer'].hidden,true);assert.equal(h.exits.length,0,'预览 Esc 不申请退出');
 h.emit('keydown',{key:'Escape'});await tick();
 assert.deepEqual(h.exits,[{token:'long-token',source:'escape-key'}]);
});
test('编辑窗口开着时本页不接键盘：不会因本页 Esc 而申请退出',async()=>{
 const h=await harness();h.drag(10,20,300,200);await h.nodes.edit.click();
 assert.equal(h.editorOpenNow?.(),undefined,'本页没有编辑器实例');
 assert.equal(h.editSources.length,1,'已交给独立编辑窗');
 assert.equal(h.exits.length,0);
});
test('无浮条确认返回只恢复框选操作，不记计算失败且可再次开始',async()=>{
 const h=await harness({scrollCanceled:true,diagnostic:true});h.drag(10,20,300,200);
 for(let i=1;i<=2;i++){h.emit('wheel',{clientX:100,clientY:100,deltaY:30});await tick();assert.equal(h.scrolls.length,i);assert.match(h.nodes.hint.textContent,/已返回框选/);assert.equal(h.nodes.copy.disabled,false);}
 assert.equal(h.traces.some(x=>x.event==='worker-error'),false);assert.equal(h.cancels(),0);
});
test('长截图中止（ok:false）后选区页交回提交锁，还能再滚轮开长截',async()=>{
 const h=await harness();h.drag(10,20,300,200);
 h.emit('wheel',{clientX:100,clientY:100,deltaY:30});await tick();
 assert.equal(h.scrolls.length,1);assert.equal(h.nodes.copy.disabled,true);
 const message='长截图已停止，未保存或复制。可继续框选或再试长截图。';
 await h.completeScroll({ok:false,message});
 assert.equal(h.nodes.hint.textContent,message);
 assert.equal(h.nodes.copy.disabled,false);assert.equal(h.nodes.save.disabled,false);
 h.emit('wheel',{clientX:100,clientY:100,deltaY:30});await tick();
 assert.equal(h.scrolls.length,2,'复位后滚轮要能再次开启长截图');
});
test('普通框选按 Esc 取消这一轮截图；处理中不接 Esc',async()=>{
 const h=await harness();
 h.emit('keydown',{key:'Escape'});await tick();
 assert.deepEqual(h.cancelReasons,['escape-key'],'空框选按 Esc 也退出');
 const h2=await harness();h2.drag(10,20,300,200);
 h2.emit('keydown',{key:'Escape'});await tick();
 assert.deepEqual(h2.cancelReasons,['escape-key'],'有选框按 Esc 整轮退出');
 let release;const gate=new Promise(resolve=>{release=resolve;});
 const h3=await harness({recordGate:gate});h3.drag(10,20,300,200);
 const clicking=h3.nodes['record-gif'].click({preventDefault(){}});
 h3.emit('keydown',{key:'Escape'});
 assert.equal(h3.cancels(),0,'录制启动处理中按 Esc 不取消');
 release();await clicking;
 h3.emit('keydown',{key:'Escape'});
 assert.equal(h3.cancels(),0,'GIF 准备阶段 Esc 不归本页管');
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

test('右键确认放弃后不带旧长图 token，仍能生成普通截图', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  await h.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'data:test' });
  h.emit('contextmenu', { button: 2, detail: 1 });
  assert.equal(h.nodes['rebox-confirm'].hidden, false);
  h.nodes['rebox-confirm-discard'].click();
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
  // 图标 + 短字（定稿样板）：保存主按钮写「保存」，旁边箭头菜单里的另存写「另存并复制」+「选择位置」；两者说明都写明并复制。
  assert.match(html, /id="save"[^>]*>[\s\S]*?<span class="bar-lbl">保存<\/span><\/button>/, '保存主按钮用短字「保存」');
  assert.match(html, /<div class="bar-menu" id="save-menu" role="menu"[^>]*><button id="save-as" type="button" role="menuitem"[^>]*><span>另存并复制<\/span><span class="bar-note">选择位置<\/span><\/button><\/div>/, '另存并复制收在保存旁的箭头菜单里');
  assert.match(html, /<button id="save-more" type="button" aria-haspopup="menu" aria-expanded="false" aria-controls="save-menu"/, '箭头声明菜单开关关系');
  assert.match(tag('save'), /title="[^"]*复制到剪贴板[^"]*"/, '保存标题写明也复制到剪贴板');
  assert.match(tag('save-as'), /title="[^"]*复制到剪贴板[^"]*"/, '另存标题写明也复制到剪贴板');
});
test('圆角开关：普通 raw 默认关，只切换不提交，开启态明显', async () => {
  const html = fs.readFileSync(path.join(__dirname, '../renderer/selection.html'), 'utf8');
  const css = fs.readFileSync(path.join(__dirname, '../renderer/selection.css'), 'utf8');
  const tag = id => html.match(new RegExp(`<button\\b[^>]*\\bid="${id}"[^>]*>`))[0];
  assert.match(tag('copy-rounded'), /aria-pressed="false"/);
  assert.match(tag('copy-rounded'), /title="勾选后，保存或复制的图片和录的 GIF 四角都透明（视频录制不带圆角）"/);
  assert.match(html, /aria-label="输出"><button id="copy-rounded"[^>]*>[\s\S]*?<span class="bar-lbl">圆角<\/span><\/button>/, '圆角开关在输出组最前，图标+短字');
  assert.match(css, /#actions #copy-rounded\[aria-pressed="true"\]\{color:#2f6f58;background:linear-gradient\(180deg,#eaf5ef 0%,#ddeee5 100%\);box-shadow:inset 0 0 0 1px rgba\(79,143,119,\.18\)\}/, '开启态薄荷底 + 8px 圆角');
  assert.match(css, /#actions #copy-rounded\{border-radius:8px;color:#56665d\}/, '圆角开关圆角 8');

  const h = await harness();
  h.drag(10, 20, 300, 200);
  assert.equal(h.nodes['copy-rounded'].hidden, false, '普通 raw 选区可见');
  assert.equal(h.nodes['copy-rounded'].getAttribute('aria-pressed'), 'false', '默认关');
  await h.nodes['copy-rounded'].click();
  assert.equal(h.nodes['copy-rounded'].getAttribute('aria-pressed'), 'true', '点击只切换');
  assert.equal(h.commits.length, 0, '开关不立即提交');
  await h.nodes['copy-rounded'].click();
  assert.equal(h.nodes['copy-rounded'].getAttribute('aria-pressed'), 'false');
});
test('圆角开关：开时复制带 true，关时旧三参；取消/失败保持，清框与重截复位', async () => {
  // 开 → 复制带 true。
  const on = await harness();
  on.drag(10, 20, 300, 200);
  await on.nodes['copy-rounded'].click();
  await on.nodes.copy.click();
  assert.equal(on.commits[0].action, 'copy');
  assert.equal(on.commits[0].rounded, true, '开时带圆角标记');
  // 关 → 旧三参。
  const off = await harness();
  off.drag(10, 20, 300, 200);
  await off.nodes.copy.click();
  assert.equal(off.commits[0].action, 'copy');
  assert.equal('rounded' in off.commits[0], false, '关时保持旧三参');
  // 重截复位：拖一个新选区回到关。
  const re = await harness();
  re.drag(10, 20, 300, 200);
  await re.nodes['copy-rounded'].click();
  re.drag(400, 300, 600, 500);
  assert.equal(re.nodes['copy-rounded'].getAttribute('aria-pressed'), 'false', '重截复位');
  // 清框复位。
  const clear = await harness();
  clear.drag(10, 20, 300, 200);
  await clear.nodes['copy-rounded'].click();
  clear.emit('contextmenu');
  assert.equal(clear.nodes['copy-rounded'].getAttribute('aria-pressed'), 'false', '清框复位');

  // 失败保持：开 → 复制失败 → 仍开且可重试。
  const f = await harness({ failOnce: true });
  f.drag(10, 20, 300, 200);
  await f.nodes['copy-rounded'].click();
  await f.nodes.copy.click();
  assert.equal(f.commits[0].rounded, true);
  assert.equal(f.nodes['copy-rounded'].getAttribute('aria-pressed'), 'true', '失败后保持');
  assert.equal(f.nodes['copy-rounded'].disabled, false, '失败后恢复');
  // 取消保持。
  const c = await harness({ cancelOnce: true });
  c.drag(10, 20, 300, 200);
  await c.nodes['copy-rounded'].click();
  await c.nodes['save-as'].click();
  assert.equal(c.commits[0].action, 'save');
  assert.equal(c.nodes['copy-rounded'].getAttribute('aria-pressed'), 'true', '取消后保持');
});
test('圆角开关：默认回车跟随开关，焦点在开关上只切换，修饰键无副作用', async () => {
  // 默认回车跟随开关。
  const enter = await harness();
  enter.drag(10, 20, 300, 200);
  await enter.nodes['copy-rounded'].click();
  enter.emit('keydown', { key: 'Enter' });
  await tick();
  assert.equal(enter.commits[0].action, 'copy');
  assert.equal(enter.commits[0].rounded, true, '默认回车跟随开关');
  // 焦点在开关上：普通回车只切换，不提交；修饰键无副作用。
  const focus = await harness();
  focus.drag(10, 20, 300, 200);
  await focus.nodes['copy-rounded'].click();
  focus.emit('keydown', { key: 'Enter', target: focus.nodes['copy-rounded'] });
  assert.equal(focus.nodes['copy-rounded'].getAttribute('aria-pressed'), 'false');
  assert.equal(focus.commits.length, 0, '开关回车不提交');
  focus.emit('keydown', { key: 'Enter', ctrlKey: true, target: focus.nodes['copy-rounded'] });
  assert.equal(focus.nodes['copy-rounded'].getAttribute('aria-pressed'), 'false');
  assert.equal(focus.commits.length, 0, '修饰键无副作用');
});
test('圆角开关：长图与编辑文档隐藏且永不传 true', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  await h.nodes['copy-rounded'].click();
  await h.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'data:test' });
  assert.equal(h.nodes['copy-rounded'].hidden, true, '长图预览时收起');
  await h.nodes.copy.click();
  assert.equal(h.commits[0].action, 'copy');
  assert.equal('rounded' in h.commits[0], false, '长图复制不带圆角标记');

  const e = await harness();
  e.drag(10, 20, 300, 200);
  await e.nodes['copy-rounded'].click();
  await e.nodes.edit.click();
  e.editorPreview({ token: 'edit-owned', thumbnail: 'data:image/png;base64,edited-thumbnail', outputSize: { width: 300, height: 200 } });
  assert.equal(e.nodes['copy-rounded'].hidden, true, '编辑文档时收起');
  await e.nodes.copy.click();
  assert.equal('rounded' in e.commits[0], false, '编辑文档复制不带圆角标记');
});
test('选框页：部分成功如实显示主进程的消息（已保存但复制失败）', async () => {
  const h = await harness({ commitResult: { ok: false, saved: true, copied: false, file: 'C:/shots/x.png',
    errors: ['复制失败：剪贴板忙'], message: '10 × 10 · 已保存到 C:/shots/x.png，但复制失败：剪贴板忙' } });
  h.drag(10, 20, 300, 200);
  await h.nodes.save.click();
  assert.match(h.nodes.hint.textContent, /已保存到 C:\/shots\/x\.png，但复制失败：剪贴板忙/);
  assert.equal(h.nodes.save.disabled, false, '部分失败后按钮恢复，可重试');
});
test('选框页：取消明确说没有复制', async () => {
  const h = await harness({ commitResult: { ok: false, canceled: true, saved: false, copied: false, errors: [],
    message: '已取消保存，没有写文件也没有复制' } });
  h.drag(10, 20, 300, 200);
  await h.nodes['save-as'].click();
  assert.match(h.nodes.hint.textContent, /已取消保存，没有写文件也没有复制/);
});
test('P0阶段提示对应原有操作，不额外提交或改变重框行为', async () => {
  const h = await harness(); h.drag(10, 20, 300, 200);
  assert.match(h.nodes.hint.textContent, /回车复制并退出/);
  assert.equal(h.commits.length, 0);
  await h.completeScroll({ ok: true, token: 'long-token', width: 751, height: 6766, preview: 'thumbnail' });
  await h.emit('wheel', { deltaY: 100, clientX: 100, clientY: 100 });
  assert.match(h.nodes.hint.textContent, /右键重框/);
  assert.equal(h.scrolls.length, 0); assert.equal(h.commits.length, 0);
  h.emit('contextmenu', { button: 2, detail: 1 });
  h.nodes['rebox-confirm-discard'].click();
  assert.equal(h.nodes['long-preview'].hidden, true); assert.equal(h.cancels(), 0);
});
for(const long of [false,true])test(`普通/长图预览共用独立编辑窗：本页只交元数据（long=${long}）`,async()=>{
  const h=await harness();h.drag(10,20,300,200);
  if(long)await h.completeScroll({ok:true,token:'long-token',width:751,height:6766,preview:'thumbnail'});
  await h.nodes.edit.click();
  assert.equal(h.commits.length,0);
  assert.equal(h.editSources.length,1);
  assert.equal(h.editSources[0].longToken,long?'long-token':undefined);
  assert.equal('dataUrl' in h.editSources[0],false,'本页不再拿原图，也不在本页建编辑器');
  assert.deepEqual(h.editSources[0].rect,{x:10,y:20,width:290,height:180});
  // 主进程带走原图去开编辑窗；本页等它交回预览缩略图。
  assert.equal(h.nodes.copy.disabled,false,'打开成功后按钮解锁（编辑窗在另一扇窗里）');
  h.editorPreview({token:'edit-owned',thumbnail:'data:image/png;base64,edited-thumbnail',outputSize:{width:300,height:200},crop:{x:0,y:0,width:300,height:200}});
  assert.equal(h.nodes['long-preview'].src,'data:image/png;base64,edited-thumbnail');assert.equal(h.nodes.retake.hidden,false);
  await h.emit('wheel',{deltaY:120,clientX:100,clientY:100});assert.equal(h.scrolls.length,0,'有编辑文档时滚轮不开长截图');
  await h.nodes.edit.click();assert.equal(h.editSources.length,1,'重开复用文档，不重新取原图覆盖标注');
  assert.deepEqual(h.editStates.map(x=>x.action),['open'],'同 token 只唤回编辑窗');
  await h.nodes.copy.click();assert.equal(h.commits.length,1);assert.equal(h.commits[0].action,'copy');
  assert.equal('edited' in h.commits[0],false,'导出现在由主进程向编辑窗取，本页不再传 PNG');
  assert.equal(h.commits[0].rect.width,290);
});
for(const long of [false,true])test(`普通和长图预览都只提交选区，不把完整 PNG 塞回本页（long=${long}）`,async()=>{
  // 导出结果只走主进程 ↔ 编辑窗那条通道；本页提交的永远只有选区与动作。
  const h=await harness();
  h.drag(10,20,300,200);
  if(long)await h.completeScroll({ok:true,token:'long-token',width:751,height:6766,preview:'thumbnail'});
  await h.nodes.edit.click();
  h.editorPreview({token:'edit-owned',thumbnail:'data:image/png;base64,edited-thumbnail',outputSize:{width:300,height:200}});
  await h.nodes.copy.click();
  assert.equal(h.commits.length,1);assert.equal(h.commits[0].action,'copy');
  assert.equal('edited' in h.commits[0],false);
  assert.equal(h.cancels(),0);
});
test('返回预览的提示只说明编辑已保留、保存或复制成功后退出，不承诺发送目标',async()=>{
  const h=await harness();h.drag(10,20,300,200);await h.nodes.edit.click();
  h.editorPreview({token:'edit-owned',thumbnail:'data:image/png;base64,edited-thumbnail',outputSize:{width:288,height:198}});
  assert.match(h.nodes.hint.textContent,/编辑已保留/);
  assert.match(h.nodes.hint.textContent,/288 × 198 像素/,'用编辑窗给的输出尺寸');
  for(const banned of ['Hana','对话','发送','8 MiB','8MiB']) assert.equal(h.nodes.hint.textContent.includes(banned),false,`提示里不能出现 ${banned}：${h.nodes.hint.textContent}`);
});
test('预览里的保存与复制都走同一个提交入口，不带编辑结果（导出由主进程负责）',async()=>{
  const h=await harness();h.drag(10,20,300,200);await h.nodes.edit.click();
  h.editorPreview({token:'edit-owned',thumbnail:'data:image/png;base64,edited-thumbnail',outputSize:{width:300,height:200}});
  await h.nodes.save.click();
  assert.equal(h.commits.length,1);assert.equal(h.commits[0].action,'save-quick');
  assert.equal('edited' in h.commits[0],false,'本页不传 PNG');
});
test('裁切与说明尺寸校验留在主进程：本页提交不带 crop/clipboardSize', async () => {
  const h = await harness(); h.drag(10, 20, 300, 200); await h.nodes.edit.click();
  h.editorPreview({ token: 'edit-owned', thumbnail: 'data:image/png;base64,edited-thumbnail', outputSize: { width: 120, height: 90 }, crop: { x: 4, y: 6, width: 120, height: 90 } });
  await h.nodes.copy.click();
  assert.equal(h.commits.length, 1);
  assert.equal('crop' in h.commits[0], false, '裁切信息只存在编辑窗与主进程之间');
  assert.equal('edited' in h.commits[0], false, '说明尺寸也由主进程核对');
});
test('预览回执缺输出尺寸时用文档尺寸，不把 undefined 写进提示', async () => {
  const h = await harness(); h.drag(10, 20, 300, 200); await h.nodes.edit.click();
  h.editorPreview({ token: 'edit-owned', thumbnail: 'data:image/png;base64,edited-thumbnail' });
  assert.match(h.nodes.hint.textContent, /580 × 360 像素/);
  assert.equal(h.nodes['long-preview'].src, 'data:image/png;base64,edited-thumbnail');
});
test('保存或复制失败只报错，预览与编辑文档都保留',async()=>{
  const h=await harness({failOnce:true});h.drag(10,20,300,200);await h.nodes.edit.click();
  h.editorPreview({token:'edit-owned',thumbnail:'data:image/png;base64,edited-thumbnail',outputSize:{width:300,height:200}});
  await h.nodes.copy.click();
  assert.equal(h.commits.length,1);assert.equal(h.cancels(),0);
  assert.match(h.nodes.hint.textContent,/暂时失败/);assert.equal(h.nodes.copy.disabled,false);
  assert.equal(h.nodes['long-preview'].src,'data:image/png;base64,edited-thumbnail','失败后预览不丢');
  assert.equal(h.editStates.filter(x=>x.action==='discard').length,0,'不丢编辑文档');
  await h.nodes.copy.click();assert.equal(h.commits.length,2,'可重试');
});
test('提交等待期间连点不重复提交',async()=>{
  let release;const gate=new Promise(resolve=>{release=resolve});
  const h=await harness({commitGate:gate});h.drag(10,20,300,200);await h.nodes.edit.click();
  h.editorPreview({token:'edit-owned',thumbnail:'data:image/png;base64,edited-thumbnail',outputSize:{width:300,height:200}});
  const sending=h.nodes.copy.click();await tick();
  assert.equal(h.nodes.copy.disabled,true,'提交中按钮禁用');await h.nodes.copy.click();
  assert.equal(h.commits.length,1);
  release();await sending;assert.equal(h.commits.length,1,'完成后再点也不会重复提交');
});
test('取消另存保留预览与编辑文档，可改复制',async()=>{
  const h=await harness({cancelOnce:true});h.drag(10,20,300,200);await h.nodes.edit.click();
  h.editorPreview({token:'edit-owned',thumbnail:'data:image/png;base64,edited-thumbnail',outputSize:{width:300,height:200}});
  await h.nodes.save.click();
  assert.equal(h.nodes.copy.disabled,false);assert.match(h.nodes.hint.textContent,/已取消保存/);
  await h.nodes.copy.click();assert.equal(h.commits.length,2);assert.equal(h.commits[1].action,'copy');
});
test('编辑打开失败不丢原选框、普通复制仍可用',async()=>{
  const h=await harness({editSourceFails:true});h.drag(10,20,300,200);await h.nodes.edit.click();assert.equal(h.nodes.copy.disabled,false);assert.match(h.nodes.hint.textContent,/成图仍保留/);
  await h.nodes.copy.click();assert.equal(h.commits.length,1);assert.equal(h.commits[0].edited,undefined);
});
test('原选区页的标题不再跟着编辑状态变：编辑窗口有自己的标题', async () => {
  const ok = await harness();
  ok.drag(10, 20, 300, 200);
  await ok.nodes.edit.click();
  assert.equal(ok.title(), '截个图 · 框选截图', '本页只负责框选，不当编辑页');
  ok.editorPreview({ token: 'edit-owned', thumbnail: 'data:image/png;base64,edited-thumbnail', outputSize: { width: 300, height: 200 } });
  assert.equal(ok.title(), '截个图 · 框选截图');
});

test('打开编辑期间锁住选区页：不重开、不重框、不提交', async () => {
  let release; const gate = new Promise(resolve => { release = resolve; });
  const h = await harness({ editSourceGate: gate });
  h.drag(10, 20, 300, 200);
  const opening = h.nodes.edit.click();
  await tick();
  assert.equal(h.nodes.edit.disabled, true, '编辑按钮锁住');
  assert.equal(h.nodes.copy.disabled, true, '输出按钮锁住');
  await h.nodes.edit.click();
  assert.equal(h.editSources.length, 1, '锁定期间不重复请求');
  h.drag(20, 30, 500, 500);
  await h.nodes.copy.click();
  assert.equal(h.commits.length, 0, '锁定期间不提交');
  release();
  await opening;
  assert.equal(h.nodes.copy.disabled, false, '打开完成解锁');
  assert.equal(h.editSources[0].rect.width, 290, '锁定期间的拖动没有改掉交给编辑窗的框');
});

test('同 token 喚回被拒时保留编辑文档并报错，不假装回到编辑', async () => {
  const h = await harness({ editStateFails: 'open' });
  h.drag(10, 20, 300, 200);
  await h.nodes.edit.click();
  h.editorPreview({ token: 'edit-owned', thumbnail: 'data:image/png;base64,edited-thumbnail', outputSize: { width: 300, height: 200 } });
  await h.nodes.edit.click();
  assert.match(h.nodes.hint.textContent, /编辑未能打开/);
  assert.equal(h.nodes['long-preview'].src, 'data:image/png;base64,edited-thumbnail', '预览不丢');
  assert.equal(h.editStates.filter(item => item.action === 'discard').length, 0, '不丢文档');
});
test('首次编辑打开失败：成图保留，仍可普通复制', async () => {
  const h = await harness({ editSourceFails: true });
  h.drag(10, 20, 300, 200);
  await h.nodes.edit.click();
  assert.deepEqual(h.editStates, [], '没拿到 token 就不发 editState');
  assert.match(h.nodes.hint.textContent, /编辑未能打开/);
  await h.nodes.copy.click();
  assert.equal(h.commits.length, 1);
  assert.equal(h.commits[0].edited, undefined, '回到未编辑的普通复制');
});
test('编辑读取中不重框不复制；回到预览后重新框选显式丢弃旧会话',async()=>{
  let release;const gate=new Promise(resolve=>{release=resolve});const h=await harness({editSourceGate:gate});h.drag(10,20,300,200);
  const opening=h.nodes.edit.click();h.drag(20,30,500,500);h.emit('keydown',{key:'Enter'});assert.equal(h.commits.length,0);release();await opening;
  h.editorPreview({token:'edit-owned',thumbnail:'data:image/png;base64,edited-thumbnail',outputSize:{width:300,height:200}});
  h.nodes.retake.click();await tick();assert.equal(h.editStates.at(-1).action,'discard');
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
test('方向键不抢编辑、工具栏与修饰键；未框选不启动',async()=>{
 const h=await harness();h.emit('keydown',{key:'ArrowDown'});assert.equal(h.scrolls.length,0);h.drag(100,100,500,700);
 for(const target of [h.nodes.edit,h.nodes.save])h.emit('keydown',{key:'ArrowDown',target});
 for(const modifier of ['ctrlKey','shiftKey','altKey','metaKey'])h.emit('keydown',{key:'ArrowDown',[modifier]:true});
 h.emit('keydown',{key:'ArrowDown',defaultPrevented:true});assert.equal(h.scrolls.length,0);
 await h.nodes.edit.click();h.emit('keydown',{key:'ArrowDown'});assert.equal(h.scrolls.length,0);
 const p=await previewHarness();p.emit('keydown',{key:'ArrowUp',target:p.nodes['viewer-scroll']});assert.equal(p.scrolls.length,0);
});
test('向上滚轮同样能进入长截图，启动参数不带正文范围',async()=>{
 const w=await harness();w.drag(100,100,500,700);await w.emit('wheel',{deltaY:-100,clientX:300,clientY:300});
 assert.equal(w.scrolls.length,1);assert.equal('content' in w.scrolls[0],false);
});

test('中断恢复图滚轮后仍显示原警告，不误报完成或重新启动采集',async()=>{
  const h=await harness();h.drag(10,20,300,200);
  const warning='计算中断，仅保留首屏原图，滚动部分未确认';
  await h.completeScroll({ok:true,token:'recovered-token',width:580,height:360,preview:'thumbnail',warning});
  await h.emit('wheel',{deltaY:100,clientX:100,clientY:100});
  assert.ok(h.nodes.hint.textContent.includes(warning));
  assert.equal(h.nodes.hint.textContent.includes('本次长图已完成'),false);
  assert.equal(h.commits.length,0);assert.equal(h.scrolls.length,0);
});

test('编辑后的缩略图键盘打开编辑：只唤回编辑窗，不误触复制',async()=>{
  const h=await harness();h.drag(10,20,300,200);await h.nodes.edit.click();
  h.editorPreview({token:'edit-owned',thumbnail:'data:image/png;base64,edited-thumbnail',outputSize:{width:300,height:200}});
  h.emit('keydown',{key:'Enter',target:h.nodes['long-preview']});await tick();
  assert.equal(h.commits.length,0);
  assert.deepEqual(h.editStates.map(x=>x.action),['open'],'同 token 唤回编辑窗');
  assert.equal(h.editSources.length,1,'不重新取源');
});

// 跨屏：一窗盖住整组屏。frame 是物理 union，screens 是相对 union 原点的物理矩形；
// 视口 1000×800 下 A 占左侧 666.67px，B 占右下 333.33×400，两屏之间的右下角是黑洞。
const DESKTOP = { frame: { width: 5760, height: 2160 },
  screens: [{ x: 0, y: 0, width: 3840, height: 2160 }, { x: 3840, y: 548, width: 1920, height: 1080 }] };
const near = (a, b) => Math.abs(a - b) < 0.6;
const cssRect = node => ({ left: parseFloat(node.style.left), top: parseFloat(node.style.top),
  width: node.offsetWidth, height: node.offsetHeight });

test('跨屏模式：跨缝选框滚轮与上下键都不进长截图，提示跨屏仅普通截图', async () => {
  const h = await harness({ mode: 'desktop', ...DESKTOP });
  assert.deepEqual(h.bodyClasses(), ['desktop-mode'], '还没框选时不算跨屏选区');
  h.drag(600, 250, 900, 500);
  assert.deepEqual(h.bodyClasses(), ['desktop-mode', 'desktop-cross-selection']);
  assert.match(h.nodes.hint.textContent, /跨屏选区仅支持普通截图/);
  await h.emit('wheel', { deltaY: 120, clientX: 800, clientY: 350 });
  assert.equal(h.scrolls.length, 0, '跨屏图不是可滚动窗口');
  assert.match(h.nodes.hint.textContent, /跨屏选区仅支持普通截图/);
  await h.emit('keydown', { key: 'ArrowUp', target: h.nodes.desktop });
  await h.emit('keydown', { key: 'ArrowDown', target: h.nodes.desktop });
  assert.equal(h.scrolls.length, 0);
  assert.match(h.nodes.hint.textContent, /跨屏选区仅支持普通截图/);
  assert.equal(h.nodes.actions.hidden, false, '被拒后仍保留保存/复制');
});

test('跨屏模式：单屏选区的滚轮与 ↑↓ 都能开始长图，副屏 owner 同样算单屏', async () => {
  const wheel = await harness({ mode: 'desktop', ...DESKTOP });
  wheel.drag(700, 250, 900, 500);
  assert.deepEqual(wheel.bodyClasses(), ['desktop-mode'], '副屏里的选框也是单屏');
  assert.doesNotMatch(wheel.nodes.hint.textContent, /跨屏选区仅支持普通截图/);
  await wheel.emit('wheel', { deltaY: 120, clientX: 800, clientY: 350 });
  assert.deepEqual(JSON.parse(JSON.stringify(wheel.scrolls[0])), { x: 700, y: 250, width: 200, height: 250 });
  for (const key of ['ArrowUp', 'ArrowDown']) {
    const h = await harness({ mode: 'desktop', ...DESKTOP });
    h.drag(700, 250, 900, 500);
    await h.emit('keydown', { key, target: h.nodes.desktop });
    assert.equal(h.scrolls.length, 1, `${key} 在单屏选区内可以开始长截图`);
  }
});

test('跨屏模式：选框移动跨缝后拒长图，移回单屏自动恢复', async () => {
  const h = await harness({ mode: 'desktop', ...DESKTOP });
  h.drag(700, 250, 900, 500);
  h.emit('pointerdown', { clientX: 750, clientY: 375 });
  h.emit('pointermove', { clientX: 670, clientY: 375 });
  h.emit('pointerup', { clientX: 670, clientY: 375 });
  assert.deepEqual(h.bodyClasses(), ['desktop-mode', 'desktop-cross-selection']);
  await h.emit('wheel', { deltaY: 100, clientX: 700, clientY: 375 });
  assert.equal(h.scrolls.length, 0);
  assert.match(h.nodes.hint.textContent, /跨屏选区仅支持普通截图/);
  h.emit('pointerdown', { clientX: 700, clientY: 375 });
  h.emit('pointermove', { clientX: 760, clientY: 375 });
  h.emit('pointerup', { clientX: 760, clientY: 375 });
  assert.deepEqual(h.bodyClasses(), ['desktop-mode']);
  await h.emit('wheel', { deltaY: 100, clientX: 850, clientY: 375 });
  assert.equal(h.scrolls.length, 1, '移回单屏后长图入口直接恢复，不用重开');
});

test('跨屏模式：拖边把选框拉过缝就拒长图，缩回单屏又恢复', async () => {
  const h = await harness({ mode: 'desktop', ...DESKTOP });
  h.drag(700, 250, 900, 500);
  h.emit('pointerdown', { clientX: 700, clientY: 375 });
  h.emit('pointermove', { clientX: 600, clientY: 375 });
  h.emit('pointerup', { clientX: 600, clientY: 375 });
  assert.deepEqual(h.bodyClasses(), ['desktop-mode', 'desktop-cross-selection']);
  await h.emit('keydown', { key: 'ArrowDown', target: h.nodes.desktop });
  assert.equal(h.scrolls.length, 0);
  h.emit('pointerdown', { clientX: 600, clientY: 375 });
  h.emit('pointermove', { clientX: 700, clientY: 375 });
  h.emit('pointerup', { clientX: 700, clientY: 375 });
  assert.deepEqual(h.bodyClasses(), ['desktop-mode']);
  await h.emit('keydown', { key: 'ArrowDown', target: h.nodes.desktop });
  assert.equal(h.scrolls.length, 1);
});

test('跨屏模式：跨缝选框只拒长图，复制/保存/另存仍提交原选区', async () => {
  for (const [id, action] of [['copy', 'copy'], ['save', 'save-quick'], ['save-as', 'save']]) {
    const h = await harness({ mode: 'desktop', ...DESKTOP });
    h.drag(600, 250, 900, 500);
    await h.nodes[id].click();
    assert.equal(h.commits.length, 1, `${id} 跨屏也要能提交`);
    assert.deepEqual(h.commits[0].rect, { x: 600, y: 250, width: 300, height: 250 });
    assert.equal(h.commits[0].action, action);
  }
});

test('跨屏模式：接缝端点按 round 判 owner，边跨 1 像素与屏间空洞都拒', async () => {
  // 右端正好落在物理接缝 3840 上：仍整框属于主屏。
  const edge = await harness({ mode: 'desktop', ...DESKTOP });
  edge.drag(664, 250, 666.6667, 500);
  assert.deepEqual(edge.bodyClasses(), ['desktop-mode'], '正好到接缝不算跨屏');
  // 再往右 1 物理像素，主屏与副屏都包不住整框。
  const one = await harness({ mode: 'desktop', ...DESKTOP });
  one.drag(664, 250, 666.9, 500);
  assert.deepEqual(one.bodyClasses(), ['desktop-mode', 'desktop-cross-selection']);
  // 副屏上方的黑底不属于任何屏幕。
  const hole = await harness({ mode: 'desktop', ...DESKTOP });
  hole.drag(700, 100, 900, 190);
  assert.deepEqual(hole.bodyClasses(), ['desktop-mode', 'desktop-cross-selection']);
});

test('跨屏模式：分数视口下仍按 round 端点判 owner，1 像素差可复现', async () => {
  const viewport = { width: 1000.5, height: 800.5 };
  const inside = await harness({ mode: 'desktop', ...DESKTOP, viewport });
  inside.drag(600, 250, 667, 500);
  assert.deepEqual(inside.bodyClasses(), ['desktop-mode'], '右端舍入到 3840 仍属主屏');
  const outside = await harness({ mode: 'desktop', ...DESKTOP, viewport });
  outside.drag(600, 250, 667.2, 500);
  assert.deepEqual(outside.bodyClasses(), ['desktop-mode', 'desktop-cross-selection'], '舍入到 3841 就跨缝');
});

test('跨屏模式：视口比例变化后按新比例重判，长图入口和控件同步更新', async () => {
  const h = await harness({ mode: 'desktop', ...DESKTOP });
  h.drag(600, 250, 667, 500);
  assert.deepEqual(h.bodyClasses(), ['desktop-mode', 'desktop-cross-selection'], '1000 宽下右端舍入到 3842，跨缝');
  h.resizeTo(1000.5, 800.5);
  assert.deepEqual(h.bodyClasses(), ['desktop-mode'], '窗口定型后右端舍入到 3840，回到单屏');
  const bar = cssRect(h.nodes.actions);
  assert.ok(bar.left + bar.width <= 1000.5 + 0.6, `工具栏按新投影重排，实际右沿 ${bar.left + bar.width}`);
  await h.emit('wheel', { deltaY: 100, clientX: 620, clientY: 375 });
  assert.equal(h.scrolls.length, 1, '重判为单屏后长图入口直接可用');
});

test('跨屏模式：副屏里的最小 48×96 物理像素选框可以接长图', async () => {
  const h = await harness({ mode: 'desktop', ...DESKTOP });
  h.drag(700, 300, 700 + 48 / 5.76, 300 + 96 / 2.7);
  assert.deepEqual(h.bodyClasses(), ['desktop-mode']);
  assert.deepEqual({ width: Math.round((700 + 48 / 5.76) * 5.76) - Math.round(700 * 5.76),
    height: Math.round((300 + 96 / 2.7) * 2.7) - Math.round(300 * 2.7) }, { width: 48, height: 96 });
  await h.emit('wheel', { deltaY: 100, clientX: 704, clientY: 317 });
  assert.equal(h.scrolls.length, 1);
});

test('跨屏模式：完成后视口变化让原框跨缝，滚轮仍报旧警告且不重开不大改 token', async () => {
  const h = await harness({ mode: 'desktop', ...DESKTOP });
  h.drag(600, 250, 666.5, 500);
  assert.deepEqual(h.bodyClasses(), ['desktop-mode'], '1000 宽下右端舍入到 3839，仍属主屏');
  const warning = '计算中断，仅保留首屏原图，滚动部分未确认';
  await h.completeScroll({ ok: true, token: 'recovered-token', width: 580, height: 360, preview: 'thumbnail', warning });
  h.resizeTo(999.5, 800);
  assert.deepEqual(h.bodyClasses(), ['desktop-mode', 'desktop-cross-selection'], '视口变窄后原框重算成跨屏');
  await h.emit('wheel', { deltaY: 100, clientX: 620, clientY: 375 });
  assert.ok(h.nodes.hint.textContent.includes(warning), '恢复警告不能被跨屏提示盖掉');
  assert.equal(h.nodes.hint.textContent.includes('跨屏选区仅支持普通截图'), false);
  assert.equal(h.scrolls.length, 0, '已成图不重新 begin');
  await h.nodes.copy.click();
  assert.equal(h.commits.length, 1);
  assert.equal(h.commits[0].longToken, 'recovered-token', 'token 不被改掉');
  assert.equal(h.commits[0].action, 'copy');
});

test('跨屏模式：取消框与右键清框都回到初始提示，不再算跨屏选区', async () => {
  const cancel = await harness({ mode: 'desktop', ...DESKTOP });
  cancel.emit('pointerdown', { clientX: 600, clientY: 250 });
  cancel.emit('pointermove', { clientX: 900, clientY: 500 });
  cancel.emit('pointercancel');
  assert.equal(cancel.commits.length, 0);
  assert.deepEqual(cancel.cancelReasons, [], '本地清框不上报后端取消');
  assert.deepEqual(cancel.bodyClasses(), ['desktop-mode']);
  assert.equal(cancel.nodes.hint.textContent, '拖动框选，可跨屏；选区内滚动接长图 · Esc 退出');
  const clear = await harness({ mode: 'desktop', ...DESKTOP });
  clear.drag(600, 250, 900, 500);
  clear.emit('contextmenu', {});
  assert.deepEqual(clear.bodyClasses(), ['desktop-mode']);
  assert.equal(clear.nodes.hint.textContent, '拖动框选，可跨屏；选区内滚动接长图 · Esc 退出');
});

test('跨屏模式：单屏选框完成长图后滚轮提示与重新框选不被跨屏提示顶掉', async () => {
  const h = await harness({ mode: 'desktop', ...DESKTOP });
  h.drag(700, 250, 900, 500);
  await h.completeScroll({ ok: true, token: 'long-token', width: 751, height: 6766, preview: 'thumbnail' });
  await h.emit('wheel', { deltaY: 100, clientX: 800, clientY: 350 });
  assert.match(h.nodes.hint.textContent, /右键重框/);
  assert.equal(h.nodes.hint.textContent.includes('跨屏选区仅支持普通截图'), false);
  assert.equal(h.scrolls.length, 0);
  assert.equal(h.cancelReasons.length, 0);
  h.emit('contextmenu', { button: 2, detail: 1 });
  h.nodes['rebox-confirm-discard'].click();
  assert.deepEqual(h.bodyClasses(), ['desktop-mode']);
  assert.equal(h.nodes.hint.textContent, '拖动框选，可跨屏；选区内滚动接长图 · Esc 退出');
});

test('跨屏模式：编辑态不丢已编辑内容，回到预览后照样提交带标注原图', async () => {
  const h = await harness({ mode: 'desktop', ...DESKTOP });
  h.drag(600, 250, 900, 500);
  await h.nodes.edit.click();
  assert.equal(h.editSources.length, 1);
  assert.equal(h.editSources[0].longToken, undefined);
  assert.equal(h.exits.length, 0, '打开编辑本身不申请退出');
  assert.equal(h.commits.length, 0);
  h.editorPreview({ token: 'edit-owned', thumbnail: 'data:image/png;base64,edited-thumbnail', outputSize: { width: 300, height: 250 } });
  assert.equal(h.nodes['long-preview'].src, 'data:image/png;base64,edited-thumbnail');
  await h.nodes.copy.click();
  assert.equal(h.commits.length, 1);
  assert.equal(h.commits[0].action, 'copy');
  assert.equal('edited' in h.commits[0], false, '跨屏编辑的导出也由主进程向编辑窗取');
});

test('跨屏模式：工具栏留在选区所在的那块真实屏幕上', async () => {
  const h = await harness({ mode: 'desktop', ...DESKTOP });
  h.drag(700, 250, 900, 500);
  const bar = cssRect(h.nodes.actions);
  assert.ok(bar.left >= 666.67, `工具栏左沿 ${bar.left} 不能进主屏`);
  assert.ok(bar.left + bar.width <= 1000 + 0.6, '工具栏右沿不能出屏');
  assert.ok(bar.top >= 202.9 - 0.6 && bar.top + bar.height <= 602.96 + 0.6, '工具栏上下不出副屏');
});

test('跨屏模式：选区落在两屏之间的黑洞时，工具栏退回最大那块屏', async () => {
  const h = await harness({ mode: 'desktop', ...DESKTOP });
  h.drag(700, 620, 950, 780);
  const bar = cssRect(h.nodes.actions);
  assert.ok(bar.left + bar.width <= 666.67 + 0.6, `工具栏整块必须在主屏内，实际右沿 ${bar.left + bar.width}`);
  assert.ok(bar.top + bar.height <= 800 + 0.6);
  assert.ok(near(parseFloat(h.nodes.hint.style.left), 333.33), '提示条也回到主屏中线');
});

test('跨屏模式：提交只带页面局部坐标，不在渲染层做任何比例换算', async () => {
  const h = await harness({ mode: 'desktop', ...DESKTOP });
  h.drag(700, 250, 900, 500);
  await h.nodes.copy.click();
  assert.deepEqual(h.commits[0].rect, { x: 700, y: 250, width: 200, height: 250 });
  assert.equal(h.commits[0].action, 'copy');
});

test('跨屏模式：只有跨屏选框才收起长截图提示，单屏选框照常提示', () => {
  const css = fs.readFileSync(path.join(__dirname, '../renderer/selection.css'), 'utf8');
  assert.ok(css.includes('body.desktop-cross-selection #long-capture-tip{display:none!important}'));
  assert.ok(css.includes('body.desktop-cross-selection:has(#box:not([hidden]))'), '自动显现规则也要有跨屏覆盖');
  assert.equal(css.includes('body.desktop-mode #long-capture-tip'), false, '不再按模式一律收起');
  const script = fs.readFileSync(path.join(__dirname, '../renderer/selection.js'), 'utf8');
  assert.ok(script.includes("classList.add('desktop-mode')"));
  assert.ok(script.includes("classList.toggle('desktop-cross-selection'"));
});

test('选区页不再创建编辑器：识别桥只在独立编辑窗口那边接', async () => {
  const h = await harness({ withRecognizeText: true });
  h.drag(10, 20, 300, 200);
  await h.nodes.edit.click();
  assert.equal(h.editorOptions(), undefined, '选区页没有 createImageEditor 回调对象');
  assert.equal(h.recognizePayloads.length, 0, '打开编辑不触发识别');
  // 本页也不再有编辑器实例变量：页面脚本里不应再引用 createImageEditor。
  const script = fs.readFileSync(path.join(__dirname, '../renderer/selection.js'), 'utf8');
  assert.equal(script.includes('createImageEditor'), false, '编辑器只在独立页面里创建');
  assert.equal(script.includes('exportClipboard'), false, '导出入口不再回到选区页');
});

// —— GIF 录制入口：只在显式点击后交给主进程实时采屏 ——
test('录制入口：没有选区时禁用，固定好普通选区后才能点', async () => {
  const idle = await harness();
  assert.equal(idle.nodes['record-gif'].disabled, true, '还没框选就不能录');
  const h = await harness();
  h.drag(10, 20, 300, 200);
  assert.equal(h.nodes['record-gif'].disabled, false);
});
test('录制入口：点「录制 GIF」才把当前矩形交给 beginRecord，成功后面板保持忙', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  await h.nodes['record-gif'].click();
  assert.deepEqual(h.records, [{ x: 10, y: 20, width: 290, height: 180 }], '只交矩形，不交图也不加字段');
  assert.match(h.nodes.hint.textContent, /已就绪/);
  assert.equal(h.nodes.save.disabled, true, '录制中其它出口一起禁用');
  assert.equal(h.nodes.copy.disabled, true);
  assert.equal(h.nodes['record-gif'].disabled, true);
  assert.equal(h.commits.length, 0, '录制不进入 PNG 保存/复制');
});
test('录制入口：跨屏选区禁用并说明仅一屏内', async () => {
  const h = await harness({ mode: 'desktop', ...DESKTOP });
  h.drag(600, 250, 900, 500);
  assert.deepEqual(h.bodyClasses(), ['desktop-mode', 'desktop-cross-selection']);
  assert.equal(h.nodes['record-gif'].disabled, true);
  await h.nodes['record-gif'].click();
  assert.equal(h.records.length, 0, '跨屏不发录制请求');
  assert.match(h.nodes.hint.textContent, /GIF 录制仅支持单屏内的选区/);
  const single = await harness({ mode: 'desktop', ...DESKTOP });
  single.drag(700, 250, 900, 500);
  assert.equal(single.nodes['record-gif'].disabled, false, '单屏内的跨屏模式选区可以录');
});
test('录制入口：长图与编辑态禁用，编辑稿不会被悄悄丢掉', async () => {
  const long = await harness();
  long.drag(10, 20, 300, 200);
  await long.completeScroll({ ok: true, token: 'long-token', width: 751, height: 6766, preview: 'thumbnail' });
  assert.equal(long.nodes['record-gif'].disabled, true);
  await long.nodes['record-gif'].click();
  assert.equal(long.records.length, 0);

  const edited = await harness();
  edited.drag(10, 20, 300, 200);
  await edited.nodes.edit.click();
  assert.equal(edited.nodes['record-gif'].disabled, true);
  await edited.nodes['record-gif'].click();
  assert.equal(edited.records.length, 0);
  assert.match(edited.nodes.hint.textContent, /编辑内容尚未保存/);
  assert.equal(edited.editStates.filter(x => x.action === 'discard').length, 0, '编辑文档与草稿必须保留');
});
test('录制入口防双击：连点只发一次请求', async () => {
  let release;
  const gate = new Promise(resolve => { release = resolve; });
  const h = await harness({ recordGate: gate });
  h.drag(10, 20, 300, 200);
  const first = h.nodes['record-gif'].click();
  const second = h.nodes['record-gif'].click();
  await tick();
  assert.equal(h.records.length, 1);
  release();
  await first; await second;
});
test('录制入口失败：错误可读、按钮与忙标记都恢复', async () => {
  const h = await harness({ recordFails: true });
  h.drag(10, 20, 300, 200);
  await h.nodes['record-gif'].click();
  assert.equal(h.records.length, 1);
  assert.match(h.nodes.hint.textContent, /GIF 录制未开始：录制预检失败/);
  assert.equal(h.nodes.save.disabled, false);
  assert.equal(h.nodes.copy.disabled, false);
  assert.equal(h.nodes['record-gif'].disabled, false, '失败后可以再点');
  await h.nodes['record-gif'].click();
  assert.equal(h.records.length, 2);
});
test('录制入口：保存/复制进行中一律禁用，取消保存后恢复', async () => {
  let release;
  const gate = new Promise(resolve => { release = resolve; });
  const h = await harness({ commitGate: gate, cancelOnce: true });
  h.drag(10, 20, 300, 200);
  const pending = h.nodes.copy.click();
  await tick();
  assert.equal(h.nodes['record-gif'].disabled, true);
  release();
  await pending;
  assert.equal(h.nodes['record-gif'].disabled, false, '取消保存后恢复录制入口');
  assert.equal(h.records.length, 0);
});
test('录制按钮文案写明单屏与 30 秒限制，不堆基础说明，且不进 PNG 动作枚举', () => {
  const html = fs.readFileSync(path.join(__dirname, '../renderer/selection.html'), 'utf8');
  const button = html.match(/<button id="record-gif"[^>]*>([\s\S]*?)<\/button>/);
  assert.ok(button, '工具栏里要有录制按钮');
  assert.match(button[1], /<span class="bar-lbl">GIF<\/span>/, '按钮短字是 GIF，图标另给');
  assert.equal((button[1].match(/<span class="bar-lbl">([^<]*)<\/span>/) || [])[1], 'GIF');
  assert.match(button[0], /title="[^"]*单屏内/);
  assert.match(button[0], /30 秒/);
  assert.doesNotMatch(button[0], /点这里才开始采屏|按 Esc 结束/, '基础操作不再写进气泡');
  const script = fs.readFileSync(path.join(__dirname, '../renderer/selection.js'), 'utf8');
  assert.doesNotMatch(script, /commit\('(record|gif)/i);
  assert.match(script, /beginRecord\(\{ x: rect\.x, y: rect\.y, width: rect\.width, height: rect\.height \}, rounded\)/);
  assert.doesNotMatch(script, /innerHTML/, '录制链路不拼 HTML');
});

test('一摞已改成自动攒、按 Ctrl+V 弹面板：选区工具栏不再有「摞一张」按钮', () => {
  const html = fs.readFileSync(path.join(__dirname, '../renderer/selection.html'), 'utf8');
  const css = fs.readFileSync(path.join(__dirname, '../renderer/selection.css'), 'utf8');
  const script = fs.readFileSync(path.join(__dirname, '../renderer/selection.js'), 'utf8');
  assert.equal(html.includes('id="stash"'), false, '选区页不该再留摞一张按钮');
  assert.equal(html.includes('摞一张'), false, '选区页不该再出现摞一张文案');
  assert.equal(css.includes('#stash'), false, '选区样式不该再留旧按钮规则');
  assert.equal(/stash|摞/.test(script), false, '选区脚本不该再管旧摞图流程');
  assert.ok(html.indexOf('id="save"') < html.indexOf('id="copy"'), '保存与复制仍在输出组里');
});

test('拖动几何没变时跳过重复 DOM 写入，松手按最后位置落框', async () => {
  const h = await harness();
  h.emit('pointerdown', { clientX: 100, clientY: 100 });
  h.emit('pointermove', { clientX: 200, clientY: 150 });
  const afterMove = h.boxStyleWrites.length;
  assert.ok(afterMove > 0, '首次拖动应写入选框几何');
  // 连续停在同一点：坐标没变，不应再写 left/top/width/height。
  h.emit('pointermove', { clientX: 200, clientY: 150 });
  h.emit('pointermove', { clientX: 200, clientY: 150 });
  h.emit('pointermove', { clientX: 200, clientY: 150 });
  assert.equal(h.boxStyleWrites.length, afterMove, '几何没变时不应重复写选框样式');
  // 松手位置和上次 move 不同：必须按最后位置落框。
  h.emit('pointerup', { clientX: 260, clientY: 180 });
  assert.equal(h.nodes.box.style.left, '100px');
  assert.equal(h.nodes.box.style.top, '100px');
  assert.equal(h.nodes.box.style.width, '160px');
  assert.equal(h.nodes.box.style.height, '80px');
  assert.equal(h.boxStyleWrites.length, afterMove + 4, '松手只需按最后位置写一次几何');
});

// 读冻结帧响应体：分块直填定长数组、零拷贝首块、长短错拒绝、取消/读失败与无 reader 回退。
test('冻结帧分块直填定长数组：非零 offset 视图按内容复制，计时保留', async () => {
  const preview = Uint8Array.from({ length: 8 }, (_, i) => i + 11);
  const sharp = Uint8Array.from({ length: 32 }, (_, i) => (i * 3 + 1) & 255);
  const backing = new Uint8Array(80).fill(0xAA);
  backing.set(preview.subarray(0, 3), 1);
  backing.set(preview.subarray(3, 6), 9);
  backing.set(preview.subarray(6, 8), 20);
  backing.set(sharp.subarray(0, 10), 33);
  backing.set(sharp.subarray(10), 45);
  const previewChunks = [backing.subarray(1, 4), new Uint8Array(0), backing.subarray(9, 12), backing.subarray(20, 22)];
  const sharpChunks = [backing.subarray(33, 43), backing.subarray(45, 67)];
  const h = await harness({ diagnostic: true, pixelsFrame: { width: 4, height: 2 },
    frameResponse: (_url, isPreview) => chunkedResponse(isPreview ? previewChunks : sharpChunks) });
  await settle();
  // 显示顺序照旧：先预览后高清，各画自己的像素尺寸。
  assert.deepEqual(h.canvasPutSizes, [[2, 1], [4, 2]]);
  assert.deepEqual([...h.canvasPuts[0].data], [...preview]);
  assert.deepEqual([...h.canvasPuts[1].data], [...sharp]);
  // 非零 offset 视图要按内容拷进新分配的定长数组，不能别名到共享底层。
  assert.notEqual(h.canvasPuts[0].buffer, backing.buffer);
  assert.notEqual(h.canvasPuts[1].buffer, backing.buffer);
  const sharpTrace = h.traces.find(row => row.event === 'selection-sharp');
  assert.ok(sharpTrace);
  assert.equal(sharpTrace.fields.chunks, 2);
  assert.equal(typeof sharpTrace.fields.firstChunkMs, 'number');
  assert.equal(typeof sharpTrace.fields.lastChunkMs, 'number');
  assert.ok(sharpTrace.fields.firstChunkMs <= sharpTrace.fields.lastChunkMs);
  assert.equal(h.traces.find(row => row.event === 'selection-timing').fields.chunks, 4);
});

test('冻结帧首块整帧且底层精确时直接用原 ArrayBuffer，不复制', async () => {
  const preview = Uint8Array.from({ length: 8 }, (_, i) => i + 21);
  const sharp = Uint8Array.from({ length: 32 }, (_, i) => (i * 7) & 255);
  const h = await harness({ diagnostic: true, pixelsFrame: { width: 4, height: 2 },
    frameResponse: (_url, isPreview) => chunkedResponse([isPreview ? preview : sharp]) });
  await settle();
  assert.deepEqual(h.canvasPutSizes, [[2, 1], [4, 2]]);
  assert.equal(h.canvasPuts[0].buffer, preview.buffer, '预览整块直取原 buffer');
  assert.equal(h.canvasPuts[1].buffer, sharp.buffer, '高清整块直取原 buffer');
  assert.deepEqual([...h.canvasPuts[1].data], [...sharp]);
});

test('首块整帧后仍有余流按长短错拒绝，不画图并走取消', async () => {
  const preview = new Uint8Array(8).fill(5);
  const h = await harness({ diagnostic: true, pixelsFrame: { width: 4, height: 2 },
    frameResponse: () => chunkedResponse([preview, new Uint8Array([1, 2, 3])]) });
  await settle();
  assert.equal(h.canvasPuts.length, 0);
  assert.deepEqual(h.cancelReasons, ['failed']);
  assert.equal(h.traces.find(row => row.event === 'renderer-error').fields.errorCode, 'image-decode');
});

test('分块总长不足或首块超长按长短错拒绝', async () => {
  for (const chunks of [[new Uint8Array(5), new Uint8Array(2)], [new Uint8Array(9)]]) {
    const h = await harness({ diagnostic: true, pixelsFrame: { width: 4, height: 2 },
      frameResponse: () => chunkedResponse(chunks) });
    await settle();
    assert.equal(h.canvasPuts.length, 0, '长度不对不画图');
    assert.deepEqual(h.cancelReasons, ['failed']);
  }
});

test('整帧长度但视图带 offset 或底层更大时按内容复制，不交底层 buffer', async () => {
  const preview = Uint8Array.from({ length: 8 }, (_, i) => i + 40);
  const shifted = new Uint8Array(16).fill(0xEE);
  shifted.set(preview, 4);
  const wide = new Uint8Array(16).fill(0xDD);
  wide.set(preview, 0);
  for (const view of [shifted.subarray(4, 12), wide.subarray(0, 8)]) {
    const h = await harness({ diagnostic: true, pixelsFrame: { width: 4, height: 2 },
      frameResponse: (_url, isPreview) => chunkedResponse(isPreview ? [view] : [new Uint8Array(32)]) });
    await settle();
    assert.deepEqual(h.canvasPutSizes, [[2, 1], [4, 2]]);
    assert.deepEqual([...h.canvasPuts[0].data], [...preview]);
    assert.notEqual(h.canvasPuts[0].buffer, view.buffer);
  }
});

test('读流失败与取消报错原样透出，不改写成尺寸错误', async () => {
  const failures = [Object.assign(new Error('The operation was aborted.'), { name: 'AbortError' }), new Error('stream broken')];
  for (const failure of failures) {
    const h = await harness({ diagnostic: true, pixelsFrame: { width: 4, height: 2 },
      frameResponse: () => ({ ok: true, body: { getReader: () => ({ read: async () => { throw failure; } }) } }) });
    await settle();
    assert.equal(h.canvasPuts.length, 0);
    assert.deepEqual(h.cancelReasons, ['failed']);
    assert.equal(h.traces.find(row => row.event === 'renderer-error').fields.errorName, failure.name);
  }
});

test('无分块能力时仍退回整块 arrayBuffer，不记分块计时', async () => {
  const preview = Uint8Array.from({ length: 8 }, (_, i) => 200 - i);
  const sharp = Uint8Array.from({ length: 32 }, (_, i) => i + 1);
  const h = await harness({ diagnostic: true, pixelsFrame: { width: 4, height: 2 },
    frameResponse: (_url, isPreview) => arrayBufferResponse((isPreview ? preview : sharp).buffer.slice(0)) });
  await settle();
  assert.deepEqual(h.canvasPutSizes, [[2, 1], [4, 2]]);
  assert.deepEqual([...h.canvasPuts[0].data], [...preview]);
  assert.deepEqual([...h.canvasPuts[1].data], [...sharp]);
  const timing = h.traces.find(row => row.event === 'selection-timing');
  assert.equal(timing.fields.chunks, undefined);
  assert.equal(timing.fields.firstChunkMs, undefined);
  const bad = await harness({ diagnostic: true, pixelsFrame: { width: 4, height: 2 },
    frameResponse: (_url, isPreview) => arrayBufferResponse(isPreview ? new Uint8Array(7).buffer : sharp.buffer.slice(0)) });
  await settle();
  assert.equal(bad.canvasPuts.length, 0, '回退路径长度不对仍拒绝');
  assert.deepEqual(bad.cancelReasons, ['failed']);
});

test('预期字节数严格校验：超项目像素上限先拒绝且不建 reader，非整数整帧同样拒绝', async () => {
  let readers = 0;
  const h = await harness({ diagnostic: true, pixelsFrame: { width: 12002, height: 12002 },
    frameResponse: () => ({ ok: true, body: { getReader: () => { readers += 1; throw new Error('不应建 reader'); } } }) });
  await settle();
  assert.equal(readers, 0);
  assert.equal(h.canvasPuts.length, 0);
  assert.deepEqual(h.cancelReasons, ['failed']);
  assert.equal(h.traces.find(row => row.event === 'renderer-error').fields.errorCode, 'image-decode');
  // 整数预览照画，非整数整帧被拒，不覆盖预览。
  const fractional = await harness({ diagnostic: true, pixelsFrame: { width: 4.5, height: 2 },
    frameResponse: (_url, isPreview) => chunkedResponse([isPreview ? new Uint8Array(8).fill(3) : new Uint8Array(36)]) });
  await settle();
  assert.deepEqual(fractional.canvasPutSizes, [[2, 1]]);
  assert.equal(fractional.traces.find(row => row.event === 'selection-sharp'), undefined);
});

test('奇数尺寸预览与整帧各按自己尺寸校验，高清长度不对保留预览', async () => {
  const preview = Uint8Array.from([1, 2, 3, 255]);
  const sharp = Uint8Array.from({ length: 36 }, (_, i) => i);
  const h = await harness({ diagnostic: true, pixelsFrame: { width: 3, height: 3 },
    frameResponse: (_url, isPreview) => chunkedResponse([isPreview ? preview : sharp]) });
  await settle();
  assert.deepEqual(h.canvasPutSizes, [[1, 1], [3, 3]]);
  assert.deepEqual([...h.canvasPuts[0].data], [...preview]);
  assert.deepEqual([...h.canvasPuts[1].data], [...sharp]);
  const broken = await harness({ diagnostic: true, pixelsFrame: { width: 4, height: 2 },
    frameResponse: (_url, isPreview) => chunkedResponse(isPreview ? [new Uint8Array(8).fill(9)] : [new Uint8Array(31)]) });
  await settle();
  assert.deepEqual(broken.canvasPutSizes, [[2, 1]]);
  assert.equal(broken.traces.find(row => row.event === 'selection-sharp'), undefined);
  assert.equal(broken.nodes['desktop-canvas'].width, 2);
});

test('收藏：没选区禁用；点星把成图收进历史不退出，再点取消，重新框选归零', async () => {
  const idle = await harness();
  assert.equal(idle.nodes.favorite.disabled, true, '没框选不能收藏');
  assert.equal(idle.nodes['favorite-more'].disabled, true);

  const h = await harness();
  h.drag(10, 20, 300, 200);
  assert.equal(h.nodes.favorite.disabled, false, '固定好选区后能收藏');
  assert.equal(h.nodes['favorite-label'].textContent, '收藏');

  await h.nodes.favorite.click();
  assert.equal(h.favorites[0].kind, 'capture');
  assert.equal(h.favorites[0].rect.width, 290);
  assert.equal(h.favorites[0].longToken, '');
  assert.equal(h.favorites[0].rounded, false);
  assert.equal(h.commits.length, 0, '收藏不退出、不提交复制保存');
  assert.equal(h.nodes.favorite.getAttribute('aria-pressed'), 'true');
  assert.equal(h.nodes['favorite-label'].textContent, '已收藏');
  assert.match(h.nodes.hint.textContent, /已收藏 · 默认分组/);

  await h.nodes.favorite.click();
  assert.deepEqual(h.favorites[1], { kind: 'set', id: 7, value: false });
  assert.equal(h.nodes.favorite.getAttribute('aria-pressed'), 'false');
  assert.equal(h.nodes['favorite-label'].textContent, '收藏');
  assert.match(h.nodes.hint.textContent, /已取消收藏/);

  await h.nodes.favorite.click();
  assert.deepEqual(h.favorites[2], { kind: 'set', id: 7, value: true });
  assert.equal(h.nodes.favorite.getAttribute('aria-pressed'), 'true');
  assert.equal(h.nodes['favorite-label'].textContent, '已收藏');
  for (const id of ['edit', 'record-gif', 'record-video', 'copy-rounded', 'save-as', 'save', 'copy', 'retake']) {
    assert.equal(h.nodes[id].textContent, '', `${id} 文案不应随收藏切换改变`);
  }

  h.drag(40, 50, 260, 220);
  assert.equal(h.nodes.favorite.getAttribute('aria-pressed'), 'false');
  assert.equal(h.nodes['favorite-label'].textContent, '收藏');
  await h.nodes.favorite.click();
  assert.equal(h.favorites.at(-1).kind, 'capture');
});

// —— 右键收藏主按钮：确保收藏成功再退出不复制；已收藏右键空白直接退出保留 ——
test('右键收藏主按钮（按钮/星星 svg/path/文字）：未收藏先收藏再退出，不复制不保存，只退出一次', async () => {
  for (const kind of ['button', 'svg', 'path', 'label']) {
    const h = await harness();
    h.drag(10, 20, 300, 200);
    const svg = { tag: 'svg' }, path = { tag: 'path' };
    h.nodes.favorite.contains = target => [h.nodes['favorite-label'], svg, path].includes(target);
    const target = kind === 'button' ? h.nodes.favorite : kind === 'label' ? h.nodes['favorite-label'] : kind === 'svg' ? svg : path;
    h.emit('contextmenu', { button: 2, detail: 1, target });
    await settle();
    assert.equal(h.favorites.length, 1, `${kind}：右键只写一次收藏`);
    assert.equal(h.favorites[0].kind, 'capture');
    assert.equal(h.favorites[0].rect.width, 290);
    assert.equal(h.commits.length, 0, `${kind}：不复制不保存`);
    assert.deepEqual(h.cancelReasons, ['context-menu'], `${kind}：收藏成功后退出一次`);
    assert.equal(h.nodes['favorite-label'].textContent, '已收藏');
  }
});

test('右键已收藏主按钮：不取消不重复写，直接退出保留', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  await h.nodes.favorite.click();
  assert.equal(h.favorites.length, 1);
  h.emit('contextmenu', { button: 2, detail: 1, target: h.nodes.favorite });
  await settle();
  assert.equal(h.favorites.length, 1, '已有收藏绝不取消也不重复写');
  assert.deepEqual(h.favorites, [{ kind: 'capture', rect: { x: 10, y: 20, width: 290, height: 180 }, longToken: '', rounded: false }]);
  assert.equal(h.nodes.favorite.getAttribute('aria-pressed'), 'true');
  assert.equal(h.commits.length, 0);
  assert.deepEqual(h.cancelReasons, ['context-menu']);
});

test('取消收藏后仍有历史 id：右键主按钮按 id 重新收藏（favoriteSet true）再退出，不重新取图', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  await h.nodes.favorite.click();
  await h.nodes.favorite.click();
  assert.deepEqual(h.favorites[1], { kind: 'set', id: 7, value: false });
  assert.equal(h.nodes.favorite.getAttribute('aria-pressed'), 'false');
  h.emit('contextmenu', { button: 2, detail: 1, target: h.nodes.favorite });
  await settle();
  assert.equal(h.favorites.length, 3);
  assert.deepEqual(h.favorites[2], { kind: 'set', id: 7, value: true }, '取消后有 id 用 favoriteSet true，不新开 capture');
  assert.equal(h.nodes.favorite.getAttribute('aria-pressed'), 'true');
  assert.equal(h.nodes['favorite-label'].textContent, '已收藏');
  assert.deepEqual(h.cancelReasons, ['context-menu']);
  assert.equal(h.commits.length, 0);
});

test('已收藏普通选区右键空白处直接退出保留；未收藏右键仍是先清框再退出', async () => {
  const fav = await harness();
  fav.drag(10, 20, 300, 200);
  await fav.nodes.favorite.click();
  fav.emit('contextmenu', { button: 2, detail: 1 });
  await settle();
  assert.deepEqual(fav.cancelReasons, ['context-menu'], '已收藏右键空白直接退出');
  assert.equal(fav.favorites.length, 1, '不额外写收藏');
  assert.equal(fav.commits.length, 0);

  const plain = await harness();
  plain.drag(10, 20, 300, 200);
  plain.emit('contextmenu', { button: 2, detail: 1 });
  await settle();
  assert.equal(plain.cancelReasons.length, 0, '未收藏第一次右键仍是原逻辑清框');
  assert.equal(plain.nodes.box.hidden, true);
  assert.equal(plain.nodes.hint.textContent, '拖动框选 · Esc 退出');
  plain.emit('contextmenu', { button: 2, detail: 1 });
  await settle();
  assert.deepEqual(plain.cancelReasons, ['context-menu'], '没框后第二次右键退出');
  assert.equal(plain.favorites.length, 0);
});

test('右键收藏失败、回包无效或未确认已收藏：留框不退出，可重试', async () => {
  const cases = [
    { name: '抛错', options: { favoriteCaptureFails: true }, hint: /收藏没成/ },
    { name: '空回包', options: { favoriteCaptureResult: null }, hint: /收藏没成/ },
    { name: '回包 favorite=false', options: { favoriteCaptureResult: { id: 7, favorite: false, groups: [] } }, hint: /收藏没成/ },
  ];
  for (const item of cases) {
    const h = await harness(item.options);
    h.drag(10, 20, 300, 200);
    h.emit('contextmenu', { button: 2, detail: 1, target: h.nodes.favorite });
    await settle();
    assert.equal(h.cancelReasons.length, 0, `${item.name}：失败不退出`);
    assert.equal(h.nodes.box.hidden, false, `${item.name}：选区框还在`);
    assert.equal(h.nodes.actions.hidden, false, `${item.name}：工具条还在`);
    assert.match(h.nodes.hint.textContent, item.hint, item.name);
    assert.equal(h.nodes.favorite.getAttribute('aria-pressed'), 'false');
    assert.equal(h.nodes.favorite.disabled, false, `${item.name}：解除 busy 可重试`);
    assert.equal(h.commits.length, 0);
  }
});

test('取消后有 id 但 favoriteSet(true) 回包没确认收藏：仍留框不退出', async () => {
  const h = await harness({ favoriteSetResult: (id, value) => value ? { id, favorite: false, groups: [] } : { id, favorite: false, groups: [] } });
  h.drag(10, 20, 300, 200);
  await h.nodes.favorite.click();
  await h.nodes.favorite.click();
  h.emit('contextmenu', { button: 2, detail: 1, target: h.nodes.favorite });
  await settle();
  assert.equal(h.cancelReasons.length, 0);
  assert.equal(h.nodes.box.hidden, false);
  assert.match(h.nodes.hint.textContent, /收藏没成/);
  assert.equal(h.nodes.favorite.disabled, false);
});

test('右键收藏异步进行中：busy 防双击与抢退，不重复写也不清框', async () => {
  let release;
  const gate = new Promise(resolve => { release = resolve; });
  const h = await harness({ favoriteCaptureGate: gate });
  h.drag(10, 20, 300, 200);
  h.emit('contextmenu', { button: 2, detail: 1, target: h.nodes.favorite });
  await tick();
  assert.equal(h.favorites.length, 1);
  assert.equal(h.nodes.favorite.disabled, true, '等待期间按钮锁住');
  h.emit('contextmenu', { button: 2, detail: 1, target: h.nodes.favorite });
  h.emit('contextmenu', { button: 2, detail: 1 });
  await tick();
  assert.equal(h.favorites.length, 1, '第二次右键不重复写');
  assert.equal(h.cancelReasons.length, 0, '回包前不抢退');
  assert.equal(h.nodes.box.hidden, false, '回包前右键空白不清框');
  release();
  await settle();
  assert.equal(h.favorites.length, 1);
  assert.deepEqual(h.cancelReasons, ['context-menu'], '成功后只退出一次');
  assert.equal(h.nodes.favorite.disabled, false);
});

test('右键收藏回包晚到：换新选区或清框后旧回包不影响新选区、不退出新选区', async () => {
  let release;
  const gate = new Promise(resolve => { release = resolve; });
  const h = await harness({ favoriteCaptureGate: gate });
  h.drag(10, 20, 300, 200);
  h.emit('contextmenu', { button: 2, detail: 1, target: h.nodes.favorite });
  await tick();
  assert.equal(h.favorites.length, 1);
  // 等待期间换一块新选区：旧回包不许把旧收藏状态/退出套到新选区上。
  h.drag(40, 50, 260, 220);
  release();
  await settle();
  assert.equal(h.cancelReasons.length, 0, '旧回包不得退出新选区');
  assert.equal(h.nodes.favorite.getAttribute('aria-pressed'), 'false', '新选区仍是未收藏');
  assert.equal(h.nodes['favorite-label'].textContent, '收藏');
  assert.equal(h.nodes.favorite.disabled, false, '新选区按钮可用');
  assert.equal(h.commits.length, 0);
});

test('左键收藏异步期间换新选区：旧回包不污染新选区，旧 busy 不锁住新选区', async () => {
  let releaseFirst;
  const gate = new Promise(resolve => { releaseFirst = resolve; });
  const h = await harness({ favoriteCaptureGate: gate });
  h.drag(10, 20, 300, 200);
  const pending = h.nodes.favorite.click();
  await tick();
  assert.equal(h.nodes.favorite.disabled, true);
  h.drag(40, 50, 260, 220);
  assert.equal(h.nodes.favorite.disabled, false, '换选区后旧 busy 不锁住新选区按钮');
  releaseFirst();
  await pending;
  await settle();
  assert.equal(h.nodes.favorite.getAttribute('aria-pressed'), 'false', '旧 capture 回包不得把新选区标成已收藏');
  assert.equal(h.nodes['favorite-label'].textContent, '收藏');
  assert.equal(h.cancelReasons.length, 0);
});

test('第一次展开收藏分组时提示星星和分组的右键快捷方式，后续不再显示', async () => {
  const h = await harness({ favoriteGroupsList: [{ id: 11, name: '工作' }] });
  h.drag(10, 20, 300, 200);
  await h.nodes['favorite-more'].click();
  await settle();
  const panel = h.nodes['favorite-panel'];
  const tip = panel.children.find(node => node.className === 'fav-quick-tip');
  assert.ok(tip);
  assert.equal(tip.children[0].textContent, '右键星星：快捷收藏并退出截图');
  assert.deepEqual(tip.children.slice(1, 3).map(row => row.children.map(child => child.textContent)), [
    ['未收藏', '收藏到默认分组'], ['分组', '收藏到此组并退出'],
  ]);
  assert.equal(tip.children[3].textContent, '已收藏时，右键星星保留原分组并退出');
  h.emit('contextmenu', { button: 2, detail: 1 });
  assert.equal(panel.hidden, true);
  const oldChildren = panel.children.length;
  await h.nodes['favorite-more'].click();
  await settle();
  assert.ok(!panel.children.slice(oldChildren).some(node => node.className === 'fav-quick-tip'), '首次提示关闭后不再打扰');
});

test('首次提示不改变分组面板的下拉方向，空间不足时在下拉方向内滚动', async () => {
  const h = await harness({ favoriteGroupsList: [{ id: 11, name: '工作' }] });
  h.resizeTo(900, 700);
  const panel = h.nodes['favorite-panel'];
  panel.offsetHeight = 240;
  h.nodes['favorite-more'].getBoundingClientRect = () => ({ top: 456, bottom: 490 });
  h.drag(10, 20, 300, 200);
  await h.nodes['favorite-more'].click();
  await settle();
  assert.equal(panel.classList.contains('fav-panel-up'), false, '无提示时下拉内容能放下，提示不应把它翻到上面');
  assert.equal(panel.style.maxHeight, '202px', '仅为提示收紧高度并保持下拉滚动');
});

test('右键收藏分组：收藏到该组并退出截图，不切换成取消', async () => {
  const h = await harness({ favoriteGroupsList: [{ id: 11, name: '工作' }] });
  h.drag(10, 20, 300, 200);
  await h.nodes['favorite-more'].click();
  await settle();
  const item = h.nodes['favorite-panel'].children.find(node => node.className === 'fav-item');
  assert.ok(item);
  item.contextmenu({ button: 0, detail: 0, preventDefault() {}, stopPropagation() {} });
  await settle();
  assert.equal(h.favorites.length, 0, '键盘菜单事件不触发右键快捷收藏');
  assert.equal(h.cancelReasons.length, 0);
  let prevented = false, stopped = false;
  item.contextmenu({ button: 2, detail: 1, preventDefault() { prevented = true; }, stopPropagation() { stopped = true; } });
  await settle();
  assert.equal(prevented, true);
  assert.equal(stopped, true);
  assert.equal(h.nodes['favorite-panel'].hidden, false, '显示收藏反馈期间先保留分组面板');
  const checkedItem = h.nodes['favorite-panel'].children.filter(node => node.className === 'fav-item').at(-1);
  assert.equal(checkedItem.getAttribute('aria-checked'), 'true', '退出前先出现分组勾选态');
  assert.deepEqual(h.cancelReasons, [], '勾选反馈还没结束时不退出');
  assert.deepEqual(h.favorites, [
    { kind: 'capture', rect: { x: 10, y: 20, width: 290, height: 180 }, longToken: '', rounded: false },
    { kind: 'groups', id: 7, groups: [11] },
  ]);
  assert.deepEqual(h.cancelReasons, [], '停留窗口里仍不退出');
  assert.equal(h.commits.length, 0);
  assert.equal(h.nodes['favorite-panel'].hidden, false);
  assert.equal(h.nodes.favorite.getAttribute('aria-pressed'), 'true');
  await new Promise(resolve => setTimeout(resolve, 350));
  assert.deepEqual(h.cancelReasons, ['context-menu']);
  assert.equal(h.nodes['favorite-panel'].hidden, true);
});

test('分组菜单开着时空白右键先收菜单不清框不退出', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  await h.nodes['favorite-more'].click();
  await settle();
  assert.equal(h.nodes['favorite-panel'].hidden, false);
  assert.equal(h.nodes['favorite-more'].getAttribute('aria-expanded'), 'true');
  const hint = h.nodes.hint.textContent;
  h.emit('contextmenu', { button: 2, detail: 1 });
  await settle();
  assert.equal(h.nodes['favorite-panel'].hidden, true, '先收菜单');
  assert.equal(h.nodes['favorite-more'].getAttribute('aria-expanded'), 'false');
  assert.equal(h.nodes.box.hidden, false, '不清框');
  assert.equal(h.nodes.actions.hidden, false);
  assert.equal(h.nodes.hint.textContent, hint);
  assert.equal(h.cancelReasons.length, 0);
  assert.equal(h.favorites.length, 0);
});

test('分组菜单取消最后一个分组即取消收藏，不落回默认分组', async () => {
  const h = await harness({ favoriteGroupsList: [{ id: 11, name: '工作' }] });
  h.drag(10, 20, 300, 200);
  await h.nodes['favorite-more'].click();
  await settle();
  const panel = h.nodes['favorite-panel'];
  assert.equal(panel.hidden, false);
  const item = panel.children.find(node => node.className === 'fav-item');
  assert.ok(item, '分组菜单渲染出分组项');
  assert.equal(item.getAttribute('aria-checked'), 'false');
  await item.click();
  await settle();
  assert.deepEqual(h.favorites.at(-1), { kind: 'groups', id: 7, groups: [11] }, '勾选分组进组并保持收藏');
  assert.equal(h.nodes.favorite.getAttribute('aria-pressed'), 'true');
  await item.click();
  await settle();
  assert.deepEqual(h.favorites.at(-1), { kind: 'set', id: 7, value: false }, '取消最后一个分组直接取消收藏');
  assert.equal(h.nodes.favorite.getAttribute('aria-pressed'), 'false');
  assert.match(h.nodes.hint.textContent, /已取消收藏/);
  assert.ok(!h.favorites.some(row => row.kind === 'groups' && row.groups.length === 0), '不发送空分组把它落回默认分组');
});

test('保存旁箭头开合另存并复制菜单：与收藏分组互斥，Esc 还焦点，菜单项仍走原 save 提交', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  assert.equal(h.nodes['save-menu'].hidden, true, '默认收起');
  await h.nodes['save-more'].click();
  assert.equal(h.nodes['save-menu'].hidden, false, '点箭头开菜单');
  assert.equal(h.nodes['save-more'].getAttribute('aria-expanded'), 'true');
  // 两个菜单互斥：开分组菜单先收另存菜单，开另存菜单先收分组菜单。
  await h.nodes['favorite-more'].click();
  await settle();
  assert.equal(h.nodes['favorite-panel'].hidden, false);
  assert.equal(h.nodes['save-menu'].hidden, true, '开分组菜单先收另存菜单');
  assert.equal(h.nodes['save-more'].getAttribute('aria-expanded'), 'false');
  await h.nodes['save-more'].click();
  assert.equal(h.nodes['save-menu'].hidden, false);
  assert.equal(h.nodes['favorite-panel'].hidden, true, '开另存菜单先收分组菜单');
  assert.equal(h.nodes['favorite-more'].getAttribute('aria-expanded'), 'false');
  // Esc 只收菜单、焦点回箭头，不退出也不清框。
  let prevented = 0;
  h.emit('keydown', { key: 'Escape', target: h.nodes['save-menu'], preventDefault() { prevented += 1; } });
  await settle();
  assert.equal(h.nodes['save-menu'].hidden, true);
  assert.equal(h.nodes['save-more'].getAttribute('aria-expanded'), 'false');
  assert.equal(h.nodes['save-more'].focused, true, 'Esc 后焦点回到箭头');
  assert.equal(h.cancels(), 0, 'Esc 只收菜单不退出');
  assert.equal(h.nodes.box.hidden, false, '框还在');
  assert.ok(prevented >= 1, 'Esc 被菜单吃掉');
  // 再点箭头收起；箭头上的下键也能开菜单。
  await h.nodes['save-more'].click();
  assert.equal(h.nodes['save-menu'].hidden, false);
  await h.nodes['save-more'].click();
  assert.equal(h.nodes['save-menu'].hidden, true, '再点箭头收起');
  h.emit('keydown', { key: 'ArrowDown', target: h.nodes['save-more'], preventDefault() {} });
  assert.equal(h.nodes['save-menu'].hidden, false, '箭头下键也能开菜单');
  // 菜单项还是原来的另存并复制，点完把菜单收起。
  await h.nodes['save-as'].click();
  await settle();
  assert.equal(h.commits[0].action, 'save');
  assert.equal(h.commits[0].rect.width, 290);
  assert.equal(h.nodes['save-menu'].hidden, true, '点了菜单项就收起');

  // 长图也能从菜单另存并复制，仍带长图 token。
  const long = await harness();
  long.drag(10, 20, 300, 200);
  await long.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'thumbnail' });
  await long.nodes['save-more'].click();
  assert.equal(long.nodes['save-menu'].hidden, false, '长图也能开另存菜单');
  await long.nodes['save-as'].click();
  await settle();
  assert.equal(long.commits[0].action, 'save');
  assert.equal(long.commits[0].longToken, 'long-token');
});

test('另存菜单：点外/右键只收菜单不穿透，忙态跟保存一起锁住并自动收起，换圆角也收起', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  const rectWidth = h.nodes.box.style.width;
  await h.nodes['save-more'].click();
  assert.equal(h.nodes['save-menu'].hidden, false);
  // 点菜单外：这一下只收菜单，不穿透成新框选。
  h.emit('pointerdown', { clientX: 500, clientY: 500 });
  assert.equal(h.nodes['save-menu'].hidden, true, '点外面收菜单');
  h.emit('pointermove', { clientX: 520, clientY: 520 });
  h.emit('pointerup', { clientX: 520, clientY: 520 });
  assert.equal(h.nodes.box.style.width, rectWidth, '这一下不开新框');
  assert.equal(h.nodes.actions.hidden, false, '工具栏还在');
  assert.equal(h.cancels(), 0);
  // 右键：只收菜单，不清框不退出。
  await h.nodes['save-more'].click();
  h.emit('contextmenu', { button: 2, detail: 1 });
  await settle();
  assert.equal(h.nodes['save-menu'].hidden, true, '右键只收菜单');
  assert.equal(h.nodes.box.hidden, false, '不清框');
  assert.equal(h.cancels(), 0, '不退出');

  // 忙态：箭头跟着保存一起禁用，已开的菜单自动收起，取消后解锁。
  let release;
  const gate = new Promise(resolve => { release = resolve; });
  const busy = await harness({ commitGate: gate, cancelOnce: true });
  busy.drag(10, 20, 300, 200);
  await busy.nodes['save-more'].click();
  assert.equal(busy.nodes['save-menu'].hidden, false);
  const pending = busy.nodes.copy.click();
  await tick();
  assert.equal(busy.nodes['save-more'].disabled, true, '提交中箭头一起禁用');
  assert.equal(busy.nodes['save-menu'].hidden, true, '提交开始菜单自动收起');
  release();
  await pending;
  await settle();
  assert.equal(busy.nodes['save-more'].disabled, false, '取消后解锁');
  // 换圆角是另一张成图：另存菜单也收起。
  await busy.nodes['save-more'].click();
  assert.equal(busy.nodes['save-menu'].hidden, false);
  await busy.nodes['copy-rounded'].click();
  assert.equal(busy.nodes['save-menu'].hidden, true, '换圆角也收起另存菜单');
});

test('右键不在工具栏/分组箭头/分组弹层误触，也不因右键 pointerdown 开新框', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  await h.nodes.favorite.click();
  const hint = h.nodes.hint.textContent;
  for (const target of [h.nodes.actions, h.nodes.copy, h.nodes['favorite-more'], h.nodes['favorite-panel']]) {
    h.emit('pointerdown', { button: 2, clientX: 50, clientY: 60, target });
    h.emit('contextmenu', { button: 2, detail: 1, target });
    await settle();
    assert.equal(h.cancelReasons.length, 0, '工具栏/箭头/弹层右键不退出');
    assert.equal(h.nodes.box.hidden, false);
    assert.equal(h.nodes.actions.hidden, false);
    assert.equal(h.nodes.hint.textContent, hint);
  }
  // 右键 pointerdown 落在空白处也不得开始拖新框（松手前仍是原选区）。
  h.emit('pointerdown', { button: 2, clientX: 500, clientY: 400 });
  h.emit('pointermove', { clientX: 520, clientY: 420 });
  h.emit('pointerup', { button: 2, clientX: 520, clientY: 420 });
  assert.equal(h.nodes.box.hidden, false);
  assert.equal(h.nodes.hint.textContent, hint);
  assert.equal(h.favorites.length, 1);
  assert.equal(h.commits.length, 0);
});

test('键盘触发的菜单事件不劫持：不拦默认、不清框、不收藏退出', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  await h.nodes.favorite.click();
  let prevented = false;
  h.emit('contextmenu', { button: 0, detail: 0, preventDefault() { prevented = true; } });
  await settle();
  assert.equal(prevented, false, '键盘菜单不 preventDefault');
  assert.equal(h.cancelReasons.length, 0);
  assert.equal(h.favorites.length, 1);
  assert.equal(h.nodes.box.hidden, false);
});

test('长图右键收藏主按钮：先确认收藏成功，退出仍走 requestExit 带确认保护', async () => {
  let release;
  const gate = new Promise(resolve => { release = resolve; });
  const h = await harness({ favoriteCaptureGate: gate });
  h.drag(10, 20, 300, 200);
  await h.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'data:test' });
  h.emit('contextmenu', { button: 2, detail: 1, target: h.nodes.favorite });
  await tick();
  assert.equal(h.favorites.length, 1);
  assert.equal(h.favorites[0].longToken, 'long-token', '长图收藏带长图 token');
  assert.equal(h.exits.length, 0, '收藏成功前不申请退出确认');
  assert.equal(h.cancels(), 0);
  release();
  await settle();
  assert.deepEqual(h.exits, [{ token: 'long-token', source: 'context-menu' }], '长图退出仍走 requestExit 确认');
  assert.equal(h.cancels(), 0, '不绕过确认直接 cancel');
  assert.equal(h.commits.length, 0);
});

test('长图未收藏右键预览/空白先弹确认，不顺手收藏也不退出', async () => {
  const h = await harness({ exitKept: true });
  h.drag(10, 20, 300, 200);
  await h.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'data:test' });
  for (const target of [h.nodes['long-preview'], h.nodes.desktop]) {
    h.emit('contextmenu', { button: 2, detail: 1, target });
    assert.equal(h.nodes['rebox-confirm'].hidden, false, '先弹前端确认');
    assert.equal(h.favorites.length, 0, '不顺手收藏');
    assert.deepEqual(h.exits, [], '不申请退出确认');
    assert.equal(h.cancels(), 0, '不静默丢图');
    assert.equal(h.nodes['long-preview'].hidden, false);
    h.emit('keydown', { key: 'Escape' });
    assert.equal(h.nodes['rebox-confirm'].hidden, true, 'Esc 取消确认回到保留');
    assert.equal(h.nodes['long-preview'].hidden, false);
  }
});

test('圆角改变后当前收藏状态归零：新图重新收藏按新圆角取值，右键不沿用旧图收藏', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  await h.nodes.favorite.click();
  assert.equal(h.favorites[0].rounded, false);
  assert.equal(h.nodes.favorite.getAttribute('aria-pressed'), 'true');
  h.nodes['copy-rounded'].click();
  assert.equal(h.nodes.favorite.getAttribute('aria-pressed'), 'false', '换成带圆角成图后旧收藏状态归零');
  assert.equal(h.nodes['favorite-label'].textContent, '收藏');
  h.emit('contextmenu', { button: 2, detail: 1, target: h.nodes.favorite });
  await settle();
  assert.equal(h.favorites.length, 2);
  assert.equal(h.favorites[1].kind, 'capture', '新成图重新取图收藏，不按旧 id 取消/切换');
  assert.equal(h.favorites[1].rounded, true);
  assert.deepEqual(h.cancelReasons, ['context-menu']);
  assert.equal(h.commits.length, 0);

  // 键盘在圆角开关上的回车同样走重取收藏的路径。
  const keys = await harness();
  keys.drag(10, 20, 300, 200);
  await keys.nodes.favorite.click();
  keys.emit('keydown', { key: 'Enter', target: keys.nodes['copy-rounded'], preventDefault() {} });
  assert.equal(keys.nodes.favorite.getAttribute('aria-pressed'), 'false');
  await keys.nodes.favorite.click();
  assert.equal(keys.favorites.at(-1).kind, 'capture');
  assert.equal(keys.favorites.at(-1).rounded, true);
});

test('收藏主按钮 title 提示左右键分工；click 监听不把事件对象传给 toggleFavorite', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  assert.match(h.nodes.favorite.title, /左键.*收藏/);
  assert.match(h.nodes.favorite.title, /右键收藏到默认分组并退出截图/);
  await h.nodes.favorite.click();
  assert.match(h.nodes.favorite.title, /左键取消收藏/);
  assert.match(h.nodes.favorite.title, /右键保留当前收藏并退出截图/);
  const source = fs.readFileSync(path.resolve(__dirname, '../renderer/selection.js'), 'utf8');
  assert.match(source, /favoriteBtn\?\.addEventListener\('click', \(\) => toggleFavorite\(\)\)/, 'click 监听不把事件当参数传进 toggleFavorite');
  assert.doesNotMatch(source, /addEventListener\('click',\s*toggleFavorite\)/);
});

test('长图预览不挂长标题气泡；重框确认沿用现有轻量样式与可访问语义', () => {
  const html = fs.readFileSync(path.resolve(__dirname, '../renderer/selection.html'), 'utf8');
  const script = fs.readFileSync(path.resolve(__dirname, '../renderer/selection.js'), 'utf8');
  const preview = html.match(/<img\b[^>]*\bid="long-preview"[^>]*>/)[0];
  assert.doesNotMatch(preview, /\btitle=|\bdata-tip=/, '长图预览不再挂会挡住工具条的悬停说明');
  assert.match(preview, /alt="点击放大查看已接长图"/);
  assert.doesNotMatch(script, /longPreview\.title\s*=/, '脚本也不恢复长图预览的 title 气泡');
  assert.match(html, /<div id="rebox-confirm" class="exit-confirm-overlay" hidden>/);
  assert.match(html, /id="rebox-confirm-title"[^>]*class="exit-confirm-title"/);
  assert.match(html, /role="alertdialog"[^>]*aria-modal="true"/);
  assert.match(html, /id="rebox-confirm-keep"[^>]*class="exit-confirm-keep"[^>]*>保留长图</);
  assert.match(html, /id="rebox-confirm-discard"[^>]*class="exit-confirm-discard"[^>]*>放弃并重框</);
  assert.match(html, /id="rebox-confirm-desc"[^>]*>当前长图还没保存，重框将丢弃它。</);
  assert.doesNotMatch(html, /还没收藏；放弃会丢掉当前长图/);
  const editTag = html.match(/<button\b[^>]*\bid="edit"[^>]*>/)[0];
  assert.match(editTag, /title="在独立窗口编辑完整原图，返回预览保留编辑"/);
  assert.doesNotMatch(editTag, /马赛克|画笔|直线|矩形和箭头/, '编辑按钮标题不再罗列工具');
  const favSource = script;
  assert.doesNotMatch(favSource, /从不分组里拿出去/, '分组勾选标题笔误已修');
  assert.match(favSource, /'再点一下移出此分组(?:；右键收藏到此组并退出截图)?'/);
  // 默认样式沿用 exit-confirmation.css（已在页面加载，深色由 theme.css 覆盖）。
  const exitCss = fs.readFileSync(path.resolve(__dirname, '../renderer/exit-confirmation.css'), 'utf8');
  assert.match(exitCss, /\.exit-confirm-overlay\s*\{[^}]*position:\s*fixed/);
  assert.match(exitCss, /\.exit-confirm-panel\s*\{/);
});

test('未编辑长图只留可用控件：隐藏重新框选与录制，hint 简短含点击放大/右键重框与截断警告', async () => {
  const plain = await harness();
  plain.drag(10, 20, 300, 200);
  assert.equal(plain.nodes['record-gif'].hidden, false, '普通选区录制入口照旧');
  assert.equal(plain.nodes['record-video'].hidden, false);
  assert.equal(plain.nodes.retake.hidden, true);

  const h = await harness();
  h.drag(10, 20, 300, 200);
  await h.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'thumbnail' });
  assert.equal(h.nodes.retake.hidden, true, '未编辑长图隐藏重新框选');
  assert.equal(h.nodes['record-gif'].hidden, true, '录制 GIF 在长图不可用，直接收起');
  assert.equal(h.nodes['record-video'].hidden, true, '录制视频同样收起，不留空控件');
  assert.equal(h.nodes.edit.hidden, false, '编辑仍可用于长图');
  const shortHint = h.nodes.hint.textContent;
  assert.equal(shortHint, '580 × 1800 像素 · 点击放大 · 右键重框 · 尚未保存');
  assert.ok(shortHint.length < 50, '长图提示保持简短');
  assert.equal(shortHint.includes('长图已完成'), false, '不再堆旧说明');
  assert.equal(shortHint.includes('试验检测'), false, '不再堆诊断文案');

  const warn = await harness();
  warn.drag(10, 20, 300, 200);
  const warning = '计算中断，仅保留首屏原图，滚动部分未确认';
  await warn.completeScroll({ ok: true, token: 'long-token', width: 580, height: 360, preview: 'thumbnail', warning });
  assert.equal(warn.nodes.hint.textContent, `580 × 360 像素 · 仅保留已接部分：${warning} · 点击放大 · 右键重框 · 尚未保存`);
  assert.equal(warn.nodes.retake.hidden, true);

  await h.nodes.edit.click();
  h.editorPreview({ token: 'edit-owned', thumbnail: 'data:image/png;base64,edited-thumbnail', outputSize: { width: 300, height: 200 } });
  assert.equal(h.nodes.retake.hidden, false, '编辑稿保留独有的重新框选');
  assert.equal(h.nodes['record-gif'].hidden, true, '编辑稿同样不能直接录制');
  assert.equal(h.nodes['record-video'].hidden, true);
});

test('未收藏长图右键轻量确认：默认保留、Esc 取消还焦点、Tab 切换、防穿透，放弃才重框', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  await h.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'thumbnail' });
  let prevented = 0;
  h.emit('contextmenu', { button: 2, detail: 1, target: h.nodes['long-preview'], preventDefault() { prevented += 1; } });
  assert.equal(prevented, 1);
  assert.equal(h.nodes['rebox-confirm'].hidden, false);
  assert.equal(h.nodes['rebox-confirm-keep'].focused, true, '默认聚焦保留');
  assert.equal(h.nodes['long-preview'].hidden, false);
  assert.equal(h.exits.length, 0); assert.equal(h.cancels(), 0); assert.equal(h.favorites.length, 0);
  // 确认期间鼠标/滚轮/右键/回车都不穿透到选区手势或退出。
  h.emit('pointerdown', { clientX: 100, clientY: 100 });
  h.emit('pointermove', { clientX: 300, clientY: 300 });
  h.emit('pointerup', { clientX: 300, clientY: 300 });
  assert.equal(h.nodes.box.hidden, true, '确认期间不能重开选框');
  assert.equal(h.nodes['long-preview'].hidden, false);
  h.emit('wheel', { deltaY: 100, clientX: 100, clientY: 100 });
  assert.equal(h.scrolls.length, 0);
  h.emit('contextmenu', { button: 2, detail: 1 });
  assert.equal(h.exits.length, 0); assert.equal(h.favorites.length, 0);
  h.emit('keydown', { key: 'Enter' });
  assert.equal(h.nodes['rebox-confirm'].hidden, true);
  assert.equal(h.nodes['long-preview'].hidden, false);
  assert.equal(h.nodes['rebox-confirm-keep'].focused, true);
  assert.equal(h.nodes['long-preview'].focused, true, '关确认后焦点回到长图预览');
  assert.equal(h.commits.length, 0); assert.equal(h.exits.length, 0); assert.equal(h.cancels(), 0); assert.equal(h.scrolls.length, 0);

  h.emit('contextmenu', { button: 2, detail: 1, target: h.nodes['long-preview'] });
  h.emit('keydown', { key: 'Tab' });
  assert.equal(h.nodes['rebox-confirm-discard'].focused, true);
  h.emit('keydown', { key: 'Escape' });
  assert.equal(h.nodes['rebox-confirm'].hidden, true, 'Esc 只取消确认保留长图');
  assert.equal(h.nodes['long-preview'].hidden, false);
  assert.equal(h.exits.length, 0); assert.equal(h.cancels(), 0);

  h.emit('contextmenu', { button: 2, detail: 1 });
  h.emit('keydown', { key: 'Tab' });
  h.emit('keydown', { key: 'Tab', shiftKey: true });
  assert.equal(h.nodes['rebox-confirm-keep'].focused, true);
  h.emit('keydown', { key: 'Tab' });
  h.emit('keydown', { key: 'Enter' });
  assert.equal(h.nodes['rebox-confirm'].hidden, true);
  assert.equal(h.nodes['long-preview'].hidden, true, '放弃后才回到同轮框选');
  assert.equal(h.nodes.actions.hidden, true);
  assert.equal(h.nodes.hint.textContent, '拖动框选 · Esc 退出');
  assert.equal(h.exits.length, 0); assert.equal(h.cancels(), 0, '同轮重框不关闭选区会话');
  h.drag(30, 40, 200, 150);
  await h.nodes.copy.click();
  assert.equal(h.commits.length, 1);
  assert.equal(h.commits[0].longToken, undefined, '重框后不再携带旧长图 token');
});

test('已收藏无编辑稿长图右键空白/预览直接重框；取消收藏后重新需要确认', async () => {
  const h = await harness({ exitKept: true });
  h.drag(10, 20, 300, 200);
  await h.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'thumbnail' });
  await h.nodes.favorite.click();
  assert.equal(h.nodes.favorite.getAttribute('aria-pressed'), 'true');
  const favoritesBefore = h.favorites.length;
  h.emit('contextmenu', { button: 2, detail: 1, target: h.nodes.desktop });
  assert.equal(h.nodes['rebox-confirm'].hidden, true, '已收藏直接重框，不再弹确认');
  assert.equal(h.nodes['long-preview'].hidden, true);
  assert.equal(h.exits.length, 0); assert.equal(h.cancels(), 0);
  assert.equal(h.favorites.length, favoritesBefore, '直接重框不重复写收藏');
  assert.equal(h.nodes.favorite.getAttribute('aria-pressed'), 'false', '新选区收藏状态归零');
  assert.equal(h.nodes.hint.textContent, '拖动框选 · Esc 退出');

  const h2 = await harness({ exitKept: true });
  h2.drag(10, 20, 300, 200);
  await h2.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'thumbnail' });
  await h2.nodes.favorite.click();
  await h2.nodes.favorite.click();
  assert.equal(h2.nodes.favorite.getAttribute('aria-pressed'), 'false');
  h2.emit('contextmenu', { button: 2, detail: 1, target: h2.nodes['long-preview'] });
  assert.equal(h2.nodes['rebox-confirm'].hidden, false, '取消收藏后右键重新走确认');
  assert.equal(h2.nodes['long-preview'].hidden, false);
});

test('长图右键：工具栏/箭头/弹层与收藏忙时不误触，星形右键仍收藏成功后再走退出保护', async () => {
  let release;
  const gate = new Promise(resolve => { release = resolve; });
  const h = await harness({ favoriteCaptureGate: gate });
  h.drag(10, 20, 300, 200);
  await h.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'thumbnail' });
  for (const target of [h.nodes.actions, h.nodes.copy, h.nodes['favorite-more'], h.nodes['favorite-panel']]) {
    h.emit('contextmenu', { button: 2, detail: 1, target });
    assert.equal(h.nodes['rebox-confirm'].hidden, true, '工具栏/箭头/弹层右键不弹重框确认');
    assert.equal(h.exits.length, 0);
    assert.equal(h.nodes['long-preview'].hidden, false);
  }
  h.emit('contextmenu', { button: 2, detail: 1, target: h.nodes.favorite });
  await tick();
  assert.equal(h.favorites.length, 1);
  assert.equal(h.nodes.favorite.disabled, true, '收藏等待中锁按钮');
  h.emit('contextmenu', { button: 2, detail: 1, target: h.nodes.desktop });
  assert.equal(h.nodes['rebox-confirm'].hidden, true, '收藏忙时右键空白不弹确认也不清图');
  assert.equal(h.nodes['long-preview'].hidden, false);
  assert.equal(h.exits.length, 0);
  release();
  await settle();
  assert.deepEqual(h.exits, [{ token: 'long-token', source: 'context-menu' }], '星形右键收藏成功仍走退出确认保护');
  assert.equal(h.nodes['rebox-confirm'].hidden, true);
  assert.equal(h.nodes['long-preview'].hidden, false, '退出保护期间长图保留');
});

test('长图编辑稿：重新框选保留，右键仍走退出确认保护而不是重框确认', async () => {
  const h = await harness({ exitKept: true });
  h.drag(10, 20, 300, 200);
  await h.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'thumbnail' });
  assert.equal(h.nodes.retake.hidden, true);
  await h.nodes.edit.click();
  h.editorPreview({ token: 'edit-owned', thumbnail: 'data:image/png;base64,edited-thumbnail', outputSize: { width: 300, height: 200 } });
  assert.equal(h.nodes.retake.hidden, false, '编辑稿独有重新框选保留');
  h.emit('contextmenu', { button: 2, detail: 1 });
  await tick();
  assert.equal(h.nodes['rebox-confirm'].hidden, true, '编辑稿不弹轻量重框确认');
  assert.deepEqual(h.exits, [{ token: 'edit-owned', source: 'context-menu' }]);
  assert.equal(h.cancels(), 0);
  assert.equal(h.nodes['long-preview'].hidden, false);
  assert.equal(h.editStates.filter(x => x.action === 'discard').length, 0);
  h.nodes.retake.click();
  await tick();
  assert.equal(h.editStates.at(-1).action, 'discard', '显式重新框选仍丢弃编辑会话');
});

test('重框确认：点保留或遮罩空白只保留长图，点面板内部不误关', async () => {
  const h = await harness();
  h.drag(10, 20, 300, 200);
  await h.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'thumbnail' });
  h.emit('contextmenu', { button: 2, detail: 1 });
  assert.equal(h.nodes['rebox-confirm'].hidden, false);
  h.nodes['rebox-confirm'].click({ target: h.nodes['rebox-confirm-discard'], stopPropagation() {} });
  assert.equal(h.nodes['rebox-confirm'].hidden, false, '面板内部点击不冒充当背景');
  h.nodes['rebox-confirm'].click({ target: h.nodes['rebox-confirm'], stopPropagation() {} });
  assert.equal(h.nodes['rebox-confirm'].hidden, true, '点遮罩空白按保留关闭');
  assert.equal(h.nodes['long-preview'].hidden, false);
  h.emit('contextmenu', { button: 2, detail: 1 });
  h.nodes['rebox-confirm-keep'].click({ stopPropagation() {} });
  assert.equal(h.nodes['rebox-confirm'].hidden, true);
  assert.equal(h.nodes['long-preview'].hidden, false);
  assert.equal(h.cancels(), 0); assert.equal(h.exits.length, 0);
});

test('多显示器长图确认框收敛在宿主屏内而非屏幕缝，遮罩仍全屏，Esc 只取消保留', async () => {
  const h = await harness({ mode: 'desktop', ...DESKTOP });
  h.drag(700, 250, 900, 500); // 副屏 B：CSS 666.67..1000 × 202.96..602.96
  await h.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'thumbnail' });
  h.emit('contextmenu', { button: 2, detail: 1, target: h.nodes['long-preview'] });
  assert.equal(h.nodes['rebox-confirm'].hidden, false);
  const padding = String(h.nodes['rebox-confirm'].style.padding).match(/-?\d+(?:\.\d+)?/g).map(Number);
  assert.equal(padding.length, 4, '遮罩 padding 收敛出宿主屏区域');
  const [top, right, bottom, left] = padding;
  assert.ok(near(top, 202.963 + 16), `top=${top}`);
  assert.ok(near(right, 16), `right=${right}`);
  assert.ok(near(bottom, 800 - 602.963 + 16), `bottom=${bottom}`);
  assert.ok(near(left, 666.667 + 16), `left=${left}`);
  const centerX = left + (1000 - right - left) / 2;
  assert.ok(near(centerX, 833.33), `确认框应落在副屏中心，实际 ${centerX}`);
  assert.notEqual(Math.round(centerX), 500, '不能居中在整窗屏幕缝上');
  h.emit('keydown', { key: 'Escape' });
  assert.equal(h.nodes['rebox-confirm'].hidden, true, 'Esc 只取消确认');
  assert.equal(h.nodes['long-preview'].hidden, false, '长图保留');
  assert.equal(h.nodes['rebox-confirm'].style.padding, '', '关闭后清掉跨屏 padding');
  assert.equal(h.exits.length, 0); assert.equal(h.cancels(), 0); assert.equal(h.commits.length, 0);
  // 单屏模式确认框回到默认居中 padding，不残留跨屏定位。
  const single = await harness();
  single.drag(10, 20, 300, 200);
  await single.completeScroll({ ok: true, token: 'long-token', width: 580, height: 1800, preview: 'thumbnail' });
  single.emit('contextmenu', { button: 2, detail: 1 });
  assert.equal(single.nodes['rebox-confirm'].hidden, false);
  assert.equal(single.nodes['rebox-confirm'].style.padding, '');
});
