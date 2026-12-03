'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const fs = require('node:fs');
const path = require('node:path');
const { EventEmitter } = require('node:events');
const { toPixels } = require('../core/coordinates.cjs');
const { createDiagnostics } = require('../main/diagnostics.cjs');
const os = require('node:os');
function recordingFixture(t) {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'longshot-commit-test-'));
  const r = createDiagnostics({ directory });
  t.after(async () => { r.end('cancelled'); await r.flush(); fs.rmSync(directory, { recursive: true, force: true }); });
  return { r, directory, rows: () => fs.readFileSync(r.getFile(), 'utf8').trim().split('\n').map(JSON.parse) };
}

function harness({ probeBusy = false, mismatch = false, saveFails = false, copyFails = false, deferCopy = false, cancelSave = false, dialogFails = false, diagnostics, onCaptureEnd, controlVisible = true, scaleFactors = [1], platform = 'darwin', deferSnapshot = false, badNativeFrame = false, nativeFresh = true, settings, foreground } = {}) {
  const handlers = new Map();
  const windows = [];
  const writes = [];
  const dialogs = [];
  const chosenPath = path.resolve('chosen-folder-not-written', 'chosen-image.png');
  const statuses = [];
  const copied = [];
  let foregroundQueries = 0;
  const crops = [];
  const timers = [];
  let releaseCopy;
  const copyGate = deferCopy ? new Promise(resolve => { releaseCopy = resolve; }) : Promise.resolve();
  let sourceOptions;
  let normalizationDecodes = 0;
  let scrollHooks;
  const display = { id: 7, bounds: { x: -1920, y: 0, width: platform === 'win32' ? 4 : 1920, height: platform === 'win32' ? 3 : 1080 }, scaleFactor: 2 };
  const physical = { width: display.bounds.width * 2, height: display.bounds.height * 2 };
  const bitmapInputs = [], nativeRegions = [];
  let nativeStops = 0, nativeStopped = false, rejectSnapshot;
  const nativePixels = new Uint8ClampedArray(platform === 'win32' ? physical.width * physical.height * 4 : 0);
  for(let i=0;i<nativePixels.length;i+=4)nativePixels.set([(i+13)%256,(i+24)%256,(i+35)%256,255],i);
  const nativeSource = { next: () => deferSnapshot ? new Promise((resolve, reject) => { rejectSnapshot = reject; }) : Promise.resolve({fresh:nativeFresh,width:physical.width,height:physical.height,data:badNativeFrame?new Uint8Array(4):nativePixels}),
    stop: () => { if(nativeStopped)return;nativeStopped=true;nativeStops++;rejectSnapshot?.(new Error('原生采集已取消')); } };
  const image = { isEmpty: () => false, getScaleFactors: () => scaleFactors, toPNG: () => Buffer.from('png'), getSize: () => ({ width: mismatch ? 1920 : physical.width, height: physical.height }),
    toDataURL: () => 'data:image/png;base64,test', crop: rect => { crops.push(rect); return { getSize: () => ({ width: rect.width, height: rect.height }), toPNG: () => Buffer.from('png'), toDataURL: () => `data:image/png;base64,crop-${rect.width}x${rect.height}` }; } };
  class Window extends EventEmitter {
    constructor(options) {
      super(); this.options = options; this.bounds = options; this.destroyed = false; this.webContents = new EventEmitter();
      this.webContents.mainFrame = {}; this.webContents.setWindowOpenHandler = () => {};
      windows.push(this);
    }
    setBounds(bounds) { this.bounds = bounds; }
    getBounds() { return this.bounds; }
    setContentProtection(value) { this.contentProtected = value; }
    async loadFile() {}
    show() { this.visible = true; }
    isVisible() { return Boolean(this.visible); }
    hide() { this.visible = false; }
    focus() {}
    isDestroyed() { return this.destroyed; }
    destroy() { this.destroyed = true; this.emit('closed'); }
  }
  const electron = { BrowserWindow: Window,
    dialog: { showSaveDialog: async (owner, options) => {
      dialogs.push({ owner, options });
      if (dialogFails) throw new Error('dialog unavailable');
      return cancelSave ? { canceled: true } : { canceled: false, filePath: chosenPath };
    } },
    desktopCapturer: { getSources: async options => { sourceOptions = options; return [{ display_id: '7',
      thumbnail: image }]; } },
    screen: { getDisplayNearestPoint: () => display, getCursorScreenPoint: () => ({ x: -500, y: 200 }),
      getAllDisplays: () => [display], dipToScreenRect: (owner, rect) => ({ x: Math.round(rect.x * 2), y: Math.round(rect.y * 2), width: Math.round(rect.width * 2), height: Math.round(rect.height * 2) }) },
    ipcMain: { handle: (name, fn) => handlers.set(name, fn) },
    nativeImage: { createFromBuffer: bytes => { normalizationDecodes++; if (bytes?.length >= 33 && bytes.toString('ascii',12,16) === 'IHDR') return { isEmpty: () => false, getSize: () => ({width:bytes.readUInt32BE(16),height:bytes.readUInt32BE(20)}), toPNG: () => Buffer.from('edited-png') }; return image; }, createFromBitmap: (pixels, options) => { bitmapInputs.push({pixels,options});return image; } },
    // 以已安装 Electron 44 的接口声明为准，不提供旧版 writeImage。
    ClipboardItem: class ClipboardItem { constructor(items) { this.items = items; } },
    clipboard: { write: async values => {
      if (copyFails) throw new Error('clipboard busy');
      copied.push(values);
      await copyGate;
    } }
  };
  const fakeFs = { mkdir: async () => {}, writeFile: async (file, bytes, options) => {
    if (saveFails) throw new Error('disk unavailable');
    writes.push({ file, bytes, options });
  } };
  const control = { visible: controlVisible, hides: 0, shows: 0, isVisible() { return this.visible; }, hide() { this.hides++; this.visible = false; }, show() { this.shows++; this.visible = true; } };
  const exports = {};
  const context = { module: { exports }, exports, process: { platform }, __dirname: path.resolve(__dirname, '../main'), Buffer,
    setTimeout: (fn, ms) => {
      const timer = { ms, fn, cleared: false };
      timers.push(timer);
      if (ms === 220) queueMicrotask(fn);
      return timer;
    }, clearTimeout: timer => { if (timer) timer.cleared = true; },
    require: name => name === 'electron' ? electron : name === './edited-image.cjs' ? require('../main/edited-image.cjs') : name === 'node:fs/promises' ? fakeFs :
      name === '../core/coordinates.cjs' ? { toPixels } : name === './scrolling.cjs' ? {
        installScrolling: hooks => { scrollHooks = hooks; return { cleanup() {}, finish() {}, captureRequest() {} }; }
      } : name === './win-capture.cjs' ? { createWinCapture: region => {nativeRegions.push(region);return nativeSource;} } : require(name) };
  vm.runInNewContext(fs.readFileSync(path.resolve(__dirname, '../main/screenshot.cjs'), 'utf8'), context);
  const api = context.module.exports.installScreenshot({ getControl: () => control, isProbeBusy: () => probeBusy,
    directory: path.resolve('test-output-not-written'), settings, onStatus: status => statuses.push(status), diagnostics, onCaptureEnd,
    queryForeground: options => { foregroundQueries++; return foreground === undefined ? 0 : foreground; } });
  const event = () => ({ sender: windows[0].webContents, senderFrame: windows[0].webContents.mainFrame });
  const invoke = (name, ...values) => handlers.get(name)(event(), ...values);
  return { api, windows, writes, dialogs, chosenPath, statuses, copied, crops, timers, releaseCopy, control, invoke, handlers, sourceOptions: () => sourceOptions, normalizationDecodes: () => normalizationDecodes, bitmapInputs, nativeRegions, nativePixels, nativeStops: () => nativeStops,
    cancelScroll: reason => scrollHooks.cancel(reason),
    foregroundQueries: () => foregroundQueries,
    foregroundHwnd: () => scrollHooks.getActive()?.foregroundHwnd,
    setPhase: phase => { scrollHooks.getActive().phase = phase; },
    setLongOutput: (pending = false) => { const current = scrollHooks.getActive(); current.longToken = 'long-token'; current.longPreviewPending = pending;
      current.longImage = { getSize: () => ({ width: 20, height: 500 }), toPNG: () => Buffer.from('long-png'), toDataURL: () => 'data:image/png;base64,full-size' }; } };
}

for(const hideControl of [true,false])for(const controlVisible of [true,false])for(const outcome of ['cancel','copy'])test(`入口隐藏与完成恢复矩阵 hide=${hideControl} visible=${controlVisible} outcome=${outcome}`,async()=>{
  const h=harness({controlVisible});await h.api.start({hideControl});
  assert.equal(h.control.visible,hideControl?false:controlVisible);
  assert.equal(h.control.hides,hideControl?1:0);
  assert.equal(h.timers.some(t=>t.ms===220),hideControl&&controlVisible);
  if(!hideControl)assert.equal(h.statuses.length,0,'保留画面时不在冻结前改设置页文案');
  h.invoke('shot:ready');
  if(outcome==='cancel')h.api.cancel();else await h.invoke('shot:commit',{x:0,y:0,width:10,height:10},'copy');
  assert.equal(h.control.visible,hideControl&&outcome==='copy'?false:controlVisible);
  assert.equal(h.control.shows,hideControl&&controlVisible&&outcome==='cancel'?1:0,'只恢复本次实际隐藏的窗口');
  assert.equal(h.api.isActive(),false);
});
for(const hideControl of [true,false])for(const controlVisible of [true,false])test(`冻结失败不额外弹出或隐藏设置页 hide=${hideControl} visible=${controlVisible}`,async()=>{
  const h=harness({hideControl,controlVisible,mismatch:true});await h.api.start({hideControl});
  assert.equal(h.api.isActive(),false);assert.equal(h.control.visible,controlVisible);
  assert.equal(h.control.shows,hideControl&&controlVisible?1:0);
});

test('F1：控制页已隐藏时不增加固定220ms等待，1x底图不做PNG解码往返', async () => {
  const h = harness({ controlVisible: false, platform: 'win32' }); await h.api.start();
  assert.equal(h.timers.some(t => t.ms === 220), false);
  assert.equal(h.normalizationDecodes(), 0);
  assert.equal(h.sourceOptions(), undefined, 'Windows 不再取 desktopCapturer 缩略图');
  assert.deepEqual([...h.bitmapInputs[0].pixels.slice(0,4)], [35,24,13,255]);
  assert.deepEqual([...h.nativePixels.slice(0,4)], [13,24,35,255], '原生帧不能被原地改写');
  assert.deepEqual({...h.bitmapInputs[0].options}, {width:8,height:6,scaleFactor:1}); assert.equal(h.nativeStops(), 1);
  assert.deepEqual({...h.nativeRegions[0]}, {x:-3840,y:0,width:8,height:6});
  const payload=await h.invoke('shot:init'),bmp=Buffer.from(payload.bmpBytes);
  assert.equal(payload.dataUrl,undefined,'Windows 不再把整屏拼成 base64 字符串');
  assert.equal(bmp.toString('ascii',0,2),'BM');
  assert.equal(bmp.length,54+8*6*4);
  assert.equal(bmp.readUInt32LE(2),54+8*6*4);assert.equal(bmp.readUInt32LE(10),54);
  assert.equal(bmp.readInt32LE(18),8);assert.equal(bmp.readInt32LE(22),-6);assert.equal(bmp.readUInt16LE(28),32);
  for(let i=0;i<h.nativePixels.length;i+=4){const p=h.nativePixels;assert.deepEqual([...bmp.subarray(54+i,54+i+4)],[p[i+2],p[i+1],p[i],p[i+3]]);}
  h.invoke('shot:ready'); h.api.cancel(); assert.equal(h.control.visible, false);
});
test('直接保存写进设置好的文件夹，不弹另存框', async () => {
  const folder = path.resolve('configured-folder-not-written');
  const settings = { resolveSaveFolder: () => folder, resolveAsFolder: () => folder, update: () => {} };
  const h = harness({ platform: 'win32', controlVisible: false, settings });
  await h.api.start(); await h.invoke('shot:init'); h.invoke('shot:ready');
  const result = await h.invoke('shot:commit', { x: 0, y: 0, width: 2, height: 2 }, 'save-quick');
  assert.equal(result.ok, true);
  assert.equal(h.dialogs.length, 0, '直接保存不能弹另存框');
  assert.equal(h.writes.length, 1);
  assert.equal(path.dirname(h.writes[0].file), folder);
  assert.equal(h.writes[0].bytes.toString(), 'png');
});
test('另存为从上次手选的目录开始，保存成功后记住它', async () => {
  const picked = path.resolve('picked-folder-not-written');
  const updates = [];
  const settings = { resolveSaveFolder: fallback => fallback, resolveAsFolder: () => picked, update: patch => updates.push(patch) };
  const h = harness({ platform: 'win32', controlVisible: false, settings });
  await h.api.start(); await h.invoke('shot:init'); h.invoke('shot:ready');
  const result = await h.invoke('shot:commit', { x: 0, y: 0, width: 2, height: 2 }, 'save');
  assert.equal(result.ok, true);
  assert.equal(path.dirname(h.dialogs[0].options.defaultPath), picked, '弹框起点是上次那个文件夹');
  assert.equal(updates.at(-1)?.lastSaveFolder, path.dirname(h.chosenPath), '下次再开还从这个位置开始');
});
test('Windows 普通截图仍保存PNG，不把临时BMP预览作为输出', async () => {
  const h=harness({platform:'win32',controlVisible:false});await h.api.start();
  const payload=await h.invoke('shot:init');assert.ok(payload.bmpBytes.length>54);assert.equal(payload.dataUrl,undefined);h.invoke('shot:ready');
  const result=await h.invoke('shot:commit',{x:0,y:0,width:2,height:2},'save');
  assert.equal(result.ok,true);assert.equal(h.writes.length,1);assert.equal(h.writes[0].bytes.toString(),'png');assert.equal(h.copied.length,0);
});
test('Windows 原生底图等待时取消会停止采集且不留下窗口', async () => {
  const h=harness({platform:'win32',controlVisible:false,deferSnapshot:true});const job=h.api.start();h.api.cancel();await job;
  assert.equal(h.nativeStops(),1);assert.equal(h.windows.every(w=>w.isDestroyed()),true,'取消后不留已建好的窗口');assert.equal(h.api.isActive(),false);
});
test('Windows 原生底图准备超时停止待收源，不留下过期窗口', async () => {
  const h=harness({platform:'win32',controlVisible:false,deferSnapshot:true});const job=h.api.start();h.timers.find(t=>t.ms===15000).fn();await job;
  assert.equal(h.nativeStops(),1);assert.equal(h.windows.every(w=>w.isDestroyed()),true);assert.equal(h.api.isActive(),false);assert.match(h.statuses.at(-1).message,/超时/);
});
test('Windows 原生首帧不新鲜则明确失败，不接受陈旧底图', async () => {
  const h=harness({platform:'win32',controlVisible:false,nativeFresh:false});await h.api.start();
  assert.equal(h.nativeStops(),1);assert.equal(h.windows.every(w=>w.isDestroyed()),true);assert.equal(h.api.isActive(),false);
});
test('Windows 原生底图像素不完整明确失败，不静默回退偏色缩略图', async () => {
  const h=harness({platform:'win32',controlVisible:false,badNativeFrame:true});await h.api.start();
  assert.equal(h.nativeStops(),1);assert.equal(h.windows.every(w=>w.isDestroyed()),true);assert.equal(h.sourceOptions(),undefined);assert.equal(h.api.isActive(),false);
  assert.match(h.statuses.at(-1).message,/像素不完整/);
});
test('F1：仅可见控制页隐藏后保留退场等待；非Windows仍规范化', async () => {
  const h = harness({ scaleFactors: [2] }); await h.api.start();
  assert.equal(h.timers.filter(t => t.ms === 220).length, 1);
  assert.equal(h.control.visible, false); assert.equal(h.normalizationDecodes(), 1);
  h.invoke('shot:ready'); h.api.cancel(); assert.equal(h.control.visible, true);
});

for (const diagnosticStarted of [true, false]) test(`选区窗口关闭后最终状态刷新，诊断入口不残留灰态（recording=${diagnosticStarted}）`, async () => {
  let recording = diagnosticStarted, menuEnabled = false, h;
  const refresh = () => { menuEnabled = !h.api.isActive() && !recording; };
  const diagnostics = { record() {}, end() { if (!recording) return; recording = false; refresh(); } };
  h = harness({ diagnostics, onCaptureEnd: refresh }); await h.api.start(); h.invoke('shot:ready');
  refresh(); assert.equal(menuEnabled, false);
  h.windows[0].destroy();
  assert.equal(h.api.isActive(), false); assert.equal(recording, false); assert.equal(menuEnabled, true);
});
test('预览基线：同一次Esc的自动重复不能关掉刚返回的长图', async () => {
  const h = harness(); await h.api.start(); h.invoke('shot:ready'); h.setLongOutput();
  h.windows[0].webContents.emit('before-input-event', { preventDefault() {} }, { key: 'Escape', type: 'keyDown', isAutoRepeat: true });
  assert.equal(h.api.isActive(), true); assert.equal(h.windows[0].isDestroyed(), false);
  h.windows[0].webContents.emit('before-input-event', { preventDefault() {} }, { key: 'Escape', type: 'keyDown', isAutoRepeat: false });
  assert.equal(h.api.isActive(), true, '完整长图的Esc先交给页面关闭放大预览');
  h.invoke('shot:cancel'); assert.equal(h.api.isActive(), false);
});
test('预览基线：合成过程中Esc不把完成请求改为取消', async () => {
  const h = harness(); await h.api.start(); h.invoke('shot:ready'); h.setPhase('scroll-finishing');
  h.windows[0].webContents.emit('before-input-event', { preventDefault() {} }, { key: 'Escape', type: 'keyDown', isAutoRepeat: false });
  assert.equal(h.api.isActive(), true); h.api.cancel();
});

test('原图预览仅当前窗口及有效token可读，不写文件或剪贴板', async () => {
  const h = harness(); await h.api.start(); h.invoke('shot:ready');
  assert.throws(() => h.invoke('shot:preview-image', 'long-token'), /失效/);
  h.setLongOutput(true); assert.throws(() => h.invoke('shot:preview-image', 'long-token'), /失效/);
  h.invoke('shot:preview-ready', 'long-token');
  assert.throws(() => h.invoke('shot:preview-image', 'stale'), /失效/);
  assert.throws(() => h.handlers.get('shot:preview-image')({ sender: {}, senderFrame: {} }, 'long-token'), /失效/);
  const image = h.invoke('shot:preview-image', 'long-token'); assert.equal(image.width, 20); assert.equal(image.height, 500);
  assert.equal(image.dataUrl, 'data:image/png;base64,full-size'); assert.equal(h.copied.length, 0);
  h.setPhase('saving'); assert.throws(() => h.invoke('shot:preview-image', 'long-token'), /失效/);
  h.api.cancel();
});
test('预览确认必须由当前窗口和token提交，就绪前不能写出长图', async () => {
  const traces = [], h = harness({ diagnostics: { record: (event, fields) => traces.push({ event, fields }), end() {} } });
  await h.api.start(); h.invoke('shot:ready'); h.setLongOutput(true);
  assert.equal(h.invoke('shot:preview-ready', 'stale'), false);
  assert.equal(h.handlers.get('shot:preview-ready')({ sender: {}, senderFrame: {} }, 'long-token'), false);
  await assert.rejects(h.invoke('shot:commit', { x: 1, y: 1, width: 20, height: 20 }, 'copy', 'long-token'), /预览尚未就绪/);
  assert.equal(h.copied.length, 0);
  assert.equal(h.invoke('shot:preview-ready', 'long-token'), true);
  assert.equal(h.invoke('shot:preview-ready', 'long-token'), false);
  assert.equal(traces.filter(row => row.event === 'preview-dom-ready').length, 1);
  assert.equal(traces.at(-1).fields.remoteVisibility, 'unobserved');
  await h.invoke('shot:commit', { x: 1, y: 1, width: 20, height: 20 }, 'copy', 'long-token');
  assert.equal(h.copied.length, 1);
});

test('采集失败收回使用真实失败原因，不误报取消且释放全屏窗口', async () => {
  const ends = [], h = harness({ diagnostics: { record() {}, end: reason => ends.push(reason) } });
  await h.api.start(); h.invoke('shot:ready'); h.cancelScroll('sample-error');
  assert.equal(h.api.isActive(), false); assert.equal(h.windows[0].isDestroyed(), true);
  assert.deepEqual(ends, ['sample-error']); assert.equal(h.control.visible, true);
  assert.equal(h.writes.length, 0); assert.equal(h.copied.length, 0);
});

test('诊断从快照前覆盖到取消，只接受当前选区主框架的已知事件', async () => {
  const traces = [], ends = [];
  const diagnostics = { state: () => ({ recording: true }), record: (event, fields) => { traces.push({ event, fields }); return true; }, end: reason => ends.push(reason) };
  const h = harness({ diagnostics }); await h.api.start();
  assert.equal((await h.invoke('shot:init')).diagnosticEnabled, true); h.invoke('shot:ready');
  assert.equal(h.handlers.get('shot:diagnostic')({ sender: {}, senderFrame: {} }, 'sample', { height: 1 }), false);
  assert.equal(h.invoke('shot:diagnostic', 'unknown-event', {}), false);
  assert.equal(h.invoke('shot:diagnostic', 'wheel', { accepted: false }), true);
  h.api.cancel();
  assert.deepEqual(traces.map(row => row.event).filter(event => !['window-created', 'window-loaded'].includes(event)),
    ['capture-start', 'snapshot-ready', 'selection-ready', 'wheel', 'capture-end']);
  assert.ok(traces.some(row => row.event === 'window-created'), '开窗与取帧并行，阶段要留痕');
  assert.deepEqual(ends, ['cancelled']); assert.doesNotMatch(JSON.stringify(traces), /data:image|base64/);
});

test('选区崩溃有明确错误代码，初始化失败取消不会伪装成用户取消', async () => {
  for (const crashed of [true, false]) {
    const traces = [], ends = [];
    const h = harness({ diagnostics: { state: () => ({ recording: true }), record: (event, fields) => traces.push({ event, fields }), end: reason => ends.push(reason) } });
    await h.api.start();
    if (crashed) h.windows[0].webContents.emit('render-process-gone');
    else h.invoke('shot:cancel', 'failed');
    assert.deepEqual(ends, ['failed']);
    if (crashed) assert.equal(traces.find(row => row.event === 'renderer-error').fields.errorCode, 'selection-renderer-gone');
    assert.equal(h.api.isActive(), false);
  }
});

test('选区页不启用捕获保护，避免屏蔽远程软件的框选画面', async () => {
  const h = harness();
  await h.api.start();
  assert.notEqual(h.windows[0].contentProtected, true);
  assert.equal(h.windows[0].options.transparent, true, '透明底才不会在上屏第一帧闪一块纯色');
  assert.match((await h.invoke('shot:init')).dataUrl, /^data:image/);
  h.api.dispose();
});
test('复制只写剪贴板，不创建文件：负坐标 200% 屏裁切', async () => {
  const h = harness();
  await h.api.start();
  assert.equal(h.api.isActive(), true);
  assert.equal(h.sourceOptions().thumbnailSize.width, 3840);
  await assert.rejects(() => h.handlers.get('shot:init')({ sender: {}, senderFrame: {} }), /无效/);
  assert.match((await h.invoke('shot:init')).dataUrl, /^data:image/);
  h.invoke('shot:ready');
  const result = await h.invoke('shot:commit', { x: 100, y: 50, width: 200, height: 100 }, 'copy');
  assert.equal(result.copied, true);
  assert.equal(h.writes.length, 0);
  assert.equal(h.dialogs.length, 0);
  assert.equal(result.file, undefined);
  assert.deepEqual(h.crops[0], { x: 200, y: 100, width: 400, height: 200 });
  assert.equal(h.copied[0].length, 1);
  const payload = h.copied[0][0].items['image/png'];
  assert.equal(payload.type, 'image/png');
  assert.equal(Buffer.from(await payload.arrayBuffer()).toString(), 'png');
  assert.equal(h.api.isActive(), false);
  assert.equal(h.windows[0].destroyed, true);
  assert.equal(h.statuses.at(-1).error, false);
});
test('长图输出使用明确 token 和完整长图，不退回原始小选区', async () => {
  const h = harness();
  await h.api.start(); h.invoke('shot:ready'); h.setLongOutput();
  await assert.rejects(h.invoke('shot:commit', { x: 0, y: 0, width: 10, height: 10 }, 'copy', 'old-token'), /失效/);
  const result = await h.invoke('shot:commit', { x: 0, y: 0, width: 10, height: 10 }, 'copy', 'long-token');
  assert.equal(result.ok, true);
  assert.equal(Buffer.from(await h.copied[0][0].items['image/png'].arrayBuffer()).toString(), 'long-png');
  assert.equal(h.statuses.at(-1).dimensions.height, 500);
});
test('保存先弹另存为，只写选择路径，不碰剪贴板', async () => {
  const h = harness();
  await h.api.start(); h.invoke('shot:ready');
  const result = await h.invoke('shot:commit', { x: 0, y: 0, width: 10, height: 10 }, 'save');
  assert.equal(result.ok, true);
  assert.equal(result.copied, false);
  assert.equal(h.copied.length, 0);
  assert.equal(h.writes.length, 1);
  assert.equal(h.dialogs.length, 1);
  assert.equal(h.dialogs[0].owner, h.windows[0]);
  assert.equal(h.dialogs[0].options.filters[0].extensions[0], 'png');
  assert.equal(h.writes[0].file, h.chosenPath);
  assert.equal(h.api.getLastFile(), result.file);
});
test('取消另存为保留选框，不写文件和剪贴板，还能选择复制', async () => {
  const h = harness({ cancelSave: true });
  await h.api.start(); h.invoke('shot:ready');
  const rect = { x: 0, y: 0, width: 10, height: 10 };
  const result = await h.invoke('shot:commit', rect, 'save');
  assert.equal(result.canceled, true);
  assert.equal(h.writes.length, 0);
  assert.equal(h.copied.length, 0);
  assert.equal(h.api.isActive(), true);
  assert.equal(h.windows[0].visible, true);
  assert.equal(h.api.getLastFile(), undefined);
  assert.equal((await h.invoke('shot:commit', rect, 'copy')).ok, true);
});
test('另存为窗口失败同样保留选框供重试', async () => {
  const h = harness({ dialogFails: true });
  await h.api.start(); h.invoke('shot:ready');
  const result = await h.invoke('shot:commit', { x: 0, y: 0, width: 10, height: 10 }, 'save');
  assert.equal(result.ok, false);
  assert.match(result.errors[0], /dialog unavailable/);
  assert.equal(h.api.isActive(), true);
  assert.equal(h.writes.length, 0);
  assert.equal(h.copied.length, 0);
  h.api.cancel();
});
test('遗漏或未知动作拒绝执行，不能默认捆绑', async () => {
  const h = harness();
  await h.api.start(); h.invoke('shot:ready');
  const rect = { x: 0, y: 0, width: 10, height: 10 };
  await assert.rejects(h.invoke('shot:commit', rect), /请选择/);
  await assert.rejects(h.invoke('shot:commit', rect, 'both'), /请选择/);
  assert.equal(h.copied.length, 0);
  assert.equal(h.writes.length, 0);
  h.api.cancel();
});
test('快照分辨率不完整则明确失败，不输出低清截图', async () => {
  const h = harness({ mismatch: true });
  await h.api.start();
  assert.equal(h.api.isActive(), false);
  assert.equal(h.control.visible, true);
  assert.match(h.statuses.at(-1).message, /尺寸不完整/);
  assert.equal(h.writes.length, 0);
});
test('验证进行时不启动截图', async () => {
  const h = harness({ probeBusy: true });
  await h.api.start();
  assert.equal(h.windows.length, 0);
  assert.equal(h.control.visible, true);
});
test('选区就绪后清除准备看门狗，不再限时自动清框', async () => {
  const h = harness();
  await h.api.start();
  const timer = h.timers.find(item => item.ms === 15000);
  assert.equal(timer.cleared, false);
  h.invoke('shot:ready');
  assert.equal(timer.cleared, true);
  h.api.cancel();
});
test('取消截图不写盘也不碰剪贴板', async () => {
  const h = harness();
  await h.api.start();
  h.invoke('shot:ready');
  h.invoke('shot:cancel');
  assert.equal(h.api.isActive(), false);
  assert.equal(h.control.visible, true);
  assert.equal(h.writes.length, 0);
  assert.equal(h.copied.length, 0);
});
test('越界、过小或重复提交均拒绝', async () => {
  const h = harness();
  await h.api.start(); h.invoke('shot:ready');
  await assert.rejects(h.invoke('shot:commit', { x: 0, y: 0, width: 1, height: 10 }, 'save'), /太小/);
  await assert.rejects(h.invoke('shot:commit', { x: -1, y: 0, width: 50, height: 50 }, 'save'), /超出/);
  await h.invoke('shot:commit', { x: 0, y: 0, width: 10, height: 10 }, 'save');
  await assert.rejects(h.invoke('shot:commit', { x: 0, y: 0, width: 10, height: 10 }, 'save'), /无效/);
  assert.equal(h.writes.length, 1);
});
test('保存失败不擅自复制，保留选框供重试或改选复制', async () => {
  const h = harness({ saveFails: true });
  await h.api.start(); h.invoke('shot:ready');
  const rect = { x: 0, y: 0, width: 10, height: 10 };
  const result = await h.invoke('shot:commit', rect, 'save');
  assert.equal(result.ok, false);
  assert.equal(result.copied, false);
  assert.equal(h.copied.length, 0);
  assert.equal(h.api.isActive(), true);
  assert.equal(h.windows[0].visible, true);
  assert.match(h.statuses.at(-1).message, /保存失败/);
  const copied = await h.invoke('shot:commit', rect, 'copy');
  assert.equal(copied.ok, true);
});
for(const source of ['escape-key','context-menu'])test(`预览取消保留明确来源而非误记复制：${source}`,async t=>{
 const {r,rows}=recordingFixture(t),h=harness({diagnostics:r});await h.api.start();h.invoke('shot:ready');r.startAutomatic();h.setLongOutput();
 h.invoke('shot:cancel',source);await r.flush();const end=rows().find(x=>x.event==='capture-end');
 assert.equal(end.reason,'cancelled');assert.equal(end.dismissSource,source);assert.equal(rows().some(x=>x.event==='commit-start'),false);
});
for (const [phase, reason] of [['selecting', 'cancelled'], ['saving', 'window-closed']]) {
  test(`后台记录明确关窗原因，保存中关窗不猜复制结果：${phase}`, async t => {
    const { r, rows } = recordingFixture(t), h = harness({ diagnostics: r });
    await h.api.start(); h.invoke('shot:ready'); r.startAutomatic(); h.setPhase(phase);
    h.windows[0].destroy(); await r.flush();
    assert.equal(rows().at(-2).reason, reason); assert.equal(rows().at(-1).reason, reason);
    assert.equal(rows().at(-2).ok, undefined);assert.equal(rows().at(-2).dismissSource,'window-close');
  });
}
test('真实异步复制未返回就关窗：报告只保留动作，绝不猜结果', async t => {
  const { r, rows } = recordingFixture(t), h = harness({ diagnostics: r, deferCopy: true });
  await h.api.start(); h.invoke('shot:ready'); r.startAutomatic(); h.setLongOutput();
  const pending = h.invoke('shot:commit', { x: 0, y: 0, width: 10, height: 10 }, 'copy', 'long-token');
  await r.flush(); assert.equal(rows().at(-1).event, 'commit-start');
  h.windows[0].destroy(); await r.flush();
  const final = rows().find(row => row.event === 'capture-end');
  assert.equal(final.action, 'copy'); assert.equal(final.phase, 'saving'); assert.equal(final.reason, 'window-closed');
  assert.equal(Object.hasOwn(final, 'ok'), false); assert.equal(Object.hasOwn(final, 'canceled'), false);
  assert.equal(rows().some(row => row.event === 'commit-end'), false);
  h.releaseCopy(); assert.equal((await pending).copied, true); await r.flush();
  assert.equal(rows().at(-1).reason, 'window-closed'); // 封口时确实未知，迟到结果不串入别轮。
});

test('后台结束摘要始终保留最终提交结果，不被此前大量重试挤掉', async t => {
  const { r, rows } = recordingFixture(t), h = harness({ diagnostics: r });
  await h.api.start(); h.invoke('shot:ready'); r.startAutomatic(); h.setLongOutput();
  // 穷尽普通事件和附加结束事件额度，模拟极多重试后的最终成功。
  for (let i = 0; i < 2100; i++) r.record('sample', {});
  for (let i = 0; i < 40; i++) r.record('commit-end', { action: 'save', ok: false });
  assert.equal((await h.invoke('shot:commit', { x: 0, y: 0, width: 10, height: 10 }, 'copy', 'long-token')).ok, true);
  await r.flush(); const final = rows().find(row => row.event === 'capture-end');
  assert.equal(final.action, 'copy'); assert.equal(final.ok, true); assert.equal(final.canceled, false);
});

for (const action of ['save', 'copy']) test(`自动报告与真实提交对应：${action}完成才写成功和封口`, async t => {
  const { r, directory, rows } = recordingFixture(t);
  const h = harness({ diagnostics: r, deferCopy: action === 'copy' });
  await h.api.start(); h.invoke('shot:ready');
  assert.equal(fs.readdirSync(directory).length, 0); // 普通单张阶段不生成报告。
  r.startAutomatic(); h.setLongOutput();
  const pending = h.invoke('shot:commit', { x: 0, y: 0, width: 10, height: 10 }, action, 'long-token');
  if (action === 'copy') {
    await r.flush(); assert.equal(r.state().recording, true);
    assert.equal(rows().at(-1).event, 'commit-start');
    assert.equal(rows().some(row => row.event === 'commit-end'), false); h.releaseCopy();
  }
  assert.equal((await pending).ok, true); await r.flush();
  const output = rows();
  assert.equal(output.find(row => row.event === 'commit-start').hasLongImage, true);
  assert.equal(output.find(row => row.event === 'commit-end').action, action);
  assert.equal(output.find(row => row.event === 'commit-end').ok, true);
  assert.equal(output.at(-2).event, 'capture-end'); assert.equal(output.at(-1).reason, 'completed');
  assert.doesNotMatch(JSON.stringify(output), /chosen-folder|chosen-image|long-png|filePath/);
});
for (const [option, action] of [['cancelSave', 'save'], ['saveFails', 'save'], ['copyFails', 'copy'], ['dialogFails', 'save']]) {
  test(`自动报告保留取消或失败，允许重试而不提前封口：${option}`, async t => {
    const { r, rows } = recordingFixture(t), h = harness({ diagnostics: r, [option]: true });
    await h.api.start(); h.invoke('shot:ready'); r.startAutomatic(); h.setLongOutput();
    const rect = { x: 0, y: 0, width: 10, height: 10 };
    const first = await h.invoke('shot:commit', rect, action, 'long-token'); await r.flush();
    assert.equal(first.ok, false); assert.equal(r.state().recording, true);
    assert.equal(rows().at(-1).event, 'commit-end'); assert.equal(rows().at(-1).ok, false);
    assert.equal(rows().at(-1).canceled, option === 'cancelSave');
    assert.equal(rows().some(row => row.event === 'diagnostic-end'), false);
    const second = await h.invoke('shot:commit', rect, action === 'copy' ? 'save' : 'copy', 'long-token');
    assert.equal(second.ok, true); await r.flush();
    assert.equal(rows().filter(row => row.event === 'commit-end').length, 2);
    assert.equal(rows().at(-1).reason, 'completed');
    assert.doesNotMatch(JSON.stringify(rows()), /disk unavailable|clipboard busy|dialog unavailable|chosen-folder/);
  });
}

test('必须等剪贴板异步写入完成才报告已复制', async () => {
  const h = harness({ deferCopy: true });
  await h.api.start(); h.invoke('shot:ready');
  const pending = h.invoke('shot:commit', { x: 0, y: 0, width: 10, height: 10 }, 'copy');
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(h.copied.length, 1);
  assert.equal(h.api.isActive(), true);
  assert.equal(h.api.cancel(), false);
  assert.doesNotMatch(h.statuses.at(-1).message, /已复制/);
  h.releaseCopy();
  const result = await pending;
  assert.equal(result.copied, true);
  assert.equal(h.api.isActive(), false);
});
test('复制异步失败不擅自存盘，保留选框供重试或改选保存', async () => {
  const h = harness({ copyFails: true });
  await h.api.start(); h.invoke('shot:ready');
  const rect = { x: 0, y: 0, width: 10, height: 10 };
  const result = await h.invoke('shot:commit', rect, 'copy');
  assert.equal(result.ok, false);
  assert.equal(result.copied, false);
  assert.equal(h.writes.length, 0);
  assert.equal(h.api.isActive(), true);
  assert.equal(h.windows[0].visible, true);
  assert.match(h.statuses.at(-1).message, /复制失败：clipboard busy/);
  const saved = await h.invoke('shot:commit', rect, 'save');
  assert.equal(saved.ok, true);
  assert.equal(h.writes.length, 1);
});
function editedHeader(width, height) {
  const bytes = Buffer.alloc(33); Buffer.from([137,80,78,71,13,10,26,10]).copy(bytes);
  bytes.writeUInt32BE(13,8); bytes.write('IHDR',12); bytes.writeUInt32BE(width,16); bytes.writeUInt32BE(height,20); return bytes;
}
for (const long of [false, true]) test(`编辑来源与原尺寸合成输出绑定（long=${long}）`, async () => {
  const h=harness(); await h.api.start(); h.invoke('shot:ready'); if(long)h.setLongOutput();
  const rect={x:10,y:20,width:100,height:200}, token=long?'long-token':undefined;
  const source=h.invoke('shot:edit-source',rect,token);
  assert.equal(source.width,long?20:200); assert.equal(source.height,long?500:400);
  assert.match(source.dataUrl,/full-size|crop-200x400/);
  assert.equal(h.invoke('shot:edit-source',rect,token).token,source.token,'同一成图使用同一文档');
  await assert.rejects(h.invoke('shot:commit',rect,'copy',token),/未输出原图/);
  await assert.rejects(h.invoke('shot:commit',rect,'copy',token,{token:'foreign',png:editedHeader(source.width,source.height)}),/未输出原图/);
  assert.equal(h.copied.length,0); assert.equal(h.writes.length,0); assert.equal(h.api.isActive(),true);
  const result=await h.invoke('shot:commit',rect,'copy',token,{token:source.token,png:editedHeader(source.width,source.height)});
  assert.equal(result.ok,true); assert.equal(h.copied.length,1);
  assert.equal(await h.copied[0][0].items['image/png'].text(),'edited-png');
});
test('编辑尺寸、选区、阶段和主框架校验失败不写剪贴板或文件', async()=>{
  const h=harness();await h.api.start();h.invoke('shot:ready');const rect={x:0,y:0,width:100,height:100};
  const doc=h.invoke('shot:edit-source',rect);
  for(const png of [new Uint8Array(4),editedHeader(1,1),new Uint16Array(32),{length:999999999}])await assert.rejects(h.invoke('shot:commit',rect,'copy',undefined,{token:doc.token,png}),/未输出原图/);
  await assert.rejects(h.invoke('shot:commit',{...rect,x:1},'save',undefined,{token:doc.token,png:editedHeader(200,200)}),/未输出原图/);
  assert.throws(()=>h.invoke('shot:edit-source',{...rect,x:1}),/重新框选/);
  assert.throws(()=>h.handlers.get('shot:edit-source')({sender:{},senderFrame:{}},rect),/失效/);
  h.setPhase('scrolling');assert.throws(()=>h.invoke('shot:edit-source',rect),/失效/);h.setPhase('selecting');
  assert.equal(h.copied.length,0);assert.equal(h.writes.length,0);h.api.cancel();
});
test('编辑中Esc交给页面返回，关闭编辑后普通Esc仍取消；丢弃后旧token不可提交',async()=>{
  const h=harness();await h.api.start();h.invoke('shot:ready');const rect={x:0,y:0,width:10,height:10};const doc=h.invoke('shot:edit-source',rect);
  let prevented=0;h.windows[0].webContents.emit('before-input-event',{preventDefault(){prevented++;}},{key:'Escape',type:'keyDown'});
  assert.equal(h.api.isActive(),true);assert.equal(prevented,0);
  h.invoke('shot:edit-state',doc.token,'close');
  h.invoke('shot:edit-state',doc.token,'open');
  h.invoke('shot:edit-state',doc.token,'discard');
  await assert.rejects(h.invoke('shot:commit',rect,'copy',undefined,{token:doc.token,png:editedHeader(20,20)}),/失效/);
  h.windows[0].webContents.emit('before-input-event',{preventDefault(){prevented++;}},{key:'Escape',type:'keyDown'});
  assert.equal(h.api.isActive(),false);
});
test('托盘完成入口只认真实scrolling阶段，框选/准备/收尾/保存均不出现', async () => {
  const h=harness();assert.equal(h.api.canFinishScroll(),false);await h.api.start();h.invoke('shot:ready');
  for(const phase of ['selecting','scroll-starting','scrolling','scroll-finishing','saving']) {
    h.setPhase(phase);assert.equal(h.api.canFinishScroll(),phase==='scrolling',phase);
  }
  h.setPhase('selecting');h.api.cancel();assert.equal(h.api.canFinishScroll(),false);
});

for(const options of [{cancelSave:true},{saveFails:true},{copyFails:true}])test(`编辑输出取消或失败保留文档且不回退原图 ${JSON.stringify(options)}`,async()=>{
  const h=harness(options);await h.api.start();h.invoke('shot:ready');const rect={x:0,y:0,width:10,height:10};const doc=h.invoke('shot:edit-source',rect);
  const result=await h.invoke('shot:commit',rect,options.copyFails?'copy':'save',undefined,{token:doc.token,png:editedHeader(20,20)});
  assert.equal(result.ok,false);assert.equal(h.api.isActive(),true);assert.equal(h.invoke('shot:edit-source',rect).token,doc.token);
  await assert.rejects(h.invoke('shot:commit',rect,'copy'),/未输出原图/);h.api.cancel();
});

test('截图一开始就查前台窗口句柄，长截图拿它把焦点还回去',async()=>{
  const h=harness({foreground:3211506});await h.api.start();h.invoke('shot:ready');await new Promise(resolve=>setImmediate(resolve));
  assert.equal(h.foregroundQueries(),1);assert.equal(h.foregroundHwnd(),3211506);h.api.cancel();
});

test('前台句柄查不到或失败也不拦截图，长截图桥照样可建',async()=>{
  for(const foreground of [0,undefined]){
    const h=harness({foreground});await h.api.start();h.invoke('shot:ready');await new Promise(resolve=>setImmediate(resolve));
    assert.equal(h.api.isActive(),true);assert.equal(h.foregroundHwnd(),0);h.api.cancel();
  }
  const h=harness({foreground:Promise.reject(new Error('查询失败'))});await h.api.start();h.invoke('shot:ready');
  await new Promise(resolve=>setImmediate(resolve));assert.equal(h.api.isActive(),true);h.api.cancel();
});
