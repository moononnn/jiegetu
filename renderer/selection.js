'use strict';
function diagnostic(name, fields = {}) {
  try { window.selection.diagnostic?.(name, fields)?.catch?.(() => {}); } catch { /* 诊断不影响框选。 */ }
}
window.addEventListener?.('error', event => diagnostic('renderer-error', { errorName: event.error?.name || 'Error', errorMessage: event.message }));
window.addEventListener?.('unhandledrejection', event => diagnostic('renderer-error', { errorName: event.reason?.name || 'Error', errorMessage: event.reason?.message || 'Unhandled rejection' }));
const image = document.querySelector('#desktop');
const desktopCanvas = document.querySelector('#desktop-canvas') || null;
// 冻结帧优先画在 canvas（原始 RGBA 直传），老路径（dataUrl/bmpBytes）仍走 img。
let pixelsCanvas = null;
const surface = () => pixelsCanvas || image;
const surfaceWidth = () => (pixelsCanvas ? pixelsCanvas.width : image.naturalWidth);
const surfaceHeight = () => (pixelsCanvas ? pixelsCanvas.height : image.naturalHeight);
// 像素尺寸以冻结帧为准：半分辨率预览先亮窗时画布只有一半大，不能拿画布尺寸当真实像素数。
const pixelWidth = () => (windowFrame && windowFrame.width > 0 ? windowFrame.width : surfaceWidth());
const pixelHeight = () => (windowFrame && windowFrame.height > 0 ? windowFrame.height : surfaceHeight());
const box = document.querySelector('#box');
const veil = document.querySelector('#veil');
const hint = document.querySelector('#hint');
const toolbar = document.querySelector('#actions');
const save = document.querySelector('#save');
const saveAs = document.querySelector('#save-as');
const copy = document.querySelector('#copy');
const copyRounded = document.querySelector('#copy-rounded');
const editButton = document.querySelector('#edit');
const recordGif = document.querySelector('#record-gif');
const recordVideo = document.querySelector('#record-video');
// 收藏：星本体收藏/取消，旁边箭头开多选分组菜单。
const favoriteBtn = document.querySelector('#favorite');
const favoriteMore = document.querySelector('#favorite-more');
const favoriteLabel = document.querySelector('#favorite-label');
const favoritePanel = document.querySelector('#favorite-panel');
// 保存：主按钮仍是原来的「保存并复制」，旁边箭头菜单里放原来的「另存并复制」。
const saveMore = document.querySelector('#save-more');
const saveMenu = document.querySelector('#save-menu');
// 输出动作的统一忙态锁：另存箭头跟着 #save 走，锁住时先收起另存菜单，忙时不能从菜单再提交一次。
function lockOutput(locked) {
  save.disabled = saveAs.disabled = copy.disabled = copyRounded.disabled = editButton.disabled = locked;
  if (saveMore) saveMore.disabled = locked;
  if (locked) closeSaveMenu(false);
}
// 长图右键重框的前端轻量确认（沿用 exit-confirm 样式），默认保留。
const reboxConfirm = document.querySelector('#rebox-confirm');
const reboxKeep = document.querySelector('#rebox-confirm-keep');
const reboxDiscard = document.querySelector('#rebox-confirm-discard');
let reboxConfirmOpen = false, reboxFocus = 'keep', reboxReturnFocus = null;
// 图片编辑在独立的普通窗口（有标题栏/任务栏）里进行：本页只负责把当前成图交出去、接回缩略图。
// 本页不再创建编辑器，编辑期间选区 DOM、冻结基准和选框都保持原样。
let editorDocument, editorLoading = false;
function editLocked() { return editorLoading; }
// 编辑窗口交回预览：主进程已收起编辑窗并显示本页，这里只更新预览小图与提示，不重建草稿。
function setPreviewFromEditor(payload) {
  if (!editorDocument || !payload || payload.token !== editorDocument.token) return;
  try {
    if (typeof payload.thumbnail === 'string' && payload.thumbnail.startsWith('data:image/')) {
      longPreview.src = payload.thumbnail;
      for (const [key, value] of Object.entries({ left: rect.x, top: rect.y, width: rect.width, height: rect.height })) longPreview.style[key] = `${value}px`;
      longPreview.hidden = false;
      longPreview.alt = '当前成图，点击继续编辑';
      box.hidden = true; veil.hidden = false;
      retake.hidden = false;
      hideDecorations();
    }
    // 裁切后成图尺寸是编辑窗给的输出尺寸，不是原始文档尺寸（缺字段时回退源尺寸）。
    const outputSize = payload.outputSize && Number.isInteger(payload.outputSize.width) && Number.isInteger(payload.outputSize.height)
      ? payload.outputSize : { width: editorDocument.width, height: editorDocument.height };
    hint.textContent = `${outputSize.width} × ${outputSize.height} 像素 · ${longWarning ? `仅保留已接部分：${longWarning} · ` : ''}编辑已保留 · 保存或复制成功后退出`;
  } catch (error) {
    longPreview.hidden = true;
    hideDecorations();
    hint.textContent = `缩略预览未更新：${error.message} · 编辑仍保留，点击「编辑」重试`;
  }
  placeToolbar(); editButton.focus();
}
async function openEditor() {
  clearCandidates();
  if (!ready || committing || exitPending || editorLoading || origin || !rect || rect.width < 2 || rect.height < 2) return;
  closeViewer();
  editorLoading = true;
  lockOutput(true);
  hint.textContent = '正在打开原图编辑…';
  try {
    if (editorDocument) {
      // 同 token 唤回：主进程只把编辑窗重新上屏，编辑窗里那份 DOM/草稿/历史都还在。
      await window.selection.editState(editorDocument.token, 'open');
    } else {
      // 只拿元数据：真正的原图由主进程交给独立编辑窗口。
      const source = await window.selection.editSource({ ...rect }, longToken, longWarning);
      if (!source || typeof source.token !== 'string') throw new Error('编辑来源无效');
      editorDocument = { token: source.token, width: source.width, height: source.height };
    }
    // 主进程已把编辑窗上屏、收起本页；本页不再持有编辑器。
    hint.textContent = '编辑在独立窗口中进行 · 保存或复制成功后退出';
    // 原尺寸浏览与编辑不同时保留两个解码副本。
    viewerImage.src = ''; fullSize = loadedToken = undefined;
    document.body.style.cursor = 'default';
  } catch (error) {
    hint.textContent = `编辑未能打开：${error.message} · 成图仍保留`;
  } finally {
    editorLoading = false;
    lockOutput(false);
    updateActions();
  }
}
async function discardEditorAndClear(dismissSource) {
  editorLoading = true;
  lockOutput(true);
  try {
    await window.selection.editState(editorDocument.token, 'discard');
    editorDocument = undefined;
    clearSelection(dismissSource);
  } catch (error) { hint.textContent = `未能重新框选：${error.message} · 编辑仍保留`; }
  finally { editorLoading = false; lockOutput(false); }
}
editButton.addEventListener('click', openEditor);
// 编辑窗口交回预览时的缩略图/输出尺寸：只更新本页预览，不重建草稿。
try { window.selection.onEditorPreview?.(setPreviewFromEditor); } catch { /* 旧预载没有这个通道时不影响框选。 */ }
const longPreview = document.querySelector('#long-preview');
const retake = document.querySelector('#retake');
const viewer = document.querySelector('#image-viewer');
const viewport = document.querySelector('#viewer-scroll');
const viewerImage = document.querySelector('#viewer-image');
const viewerStatus = document.querySelector('#viewer-status');
const zoomLabel = document.querySelector('#zoom-label');
const zoomIn = document.querySelector('#zoom-in'), zoomOut = document.querySelector('#zoom-out');
const zoomFit = document.querySelector('#zoom-fit'), zoomOriginal = document.querySelector('#zoom-original');
let viewerEpoch = 0, zoom = 1, fullSize, loadedToken, previousHint, viewerDrag;
let longToken, longWarning = '';
// 试验检测标记：只在缩略预览上画框，不改成图像素。
let longDecorations = [], longDecoSize = null, decoLayer;
function hideDecorations() { if (decoLayer) decoLayer.hidden = true; }
function drawDecorations() {
  if (!longDecorations.length || !longDecoSize || !rect || longPreview.hidden) { hideDecorations(); return; }
  if (decoLayer === undefined) {
    try {
      const canvas = document.createElement('canvas');
      if (!canvas || !canvas.style || !canvas.getContext || typeof document.body.appendChild !== 'function') decoLayer = null;
      else {
        canvas.id = 'long-deco';
        canvas.setAttribute?.('aria-hidden', 'true');
        canvas.style.position = 'fixed'; canvas.style.pointerEvents = 'none'; canvas.style.zIndex = '1';
        document.body.appendChild(canvas);
        decoLayer = canvas;
      }
    } catch { decoLayer = null; }
  }
  if (!decoLayer) return;
  const box = { width: rect.width, height: rect.height };
  // #long-preview 用 object-fit:contain：先算出图在框内真正画出的区域，再映射标记。
  const scale = Math.min(box.width / longDecoSize.width, box.height / longDecoSize.height);
  const insetX = (box.width - longDecoSize.width * scale) / 2, insetY = (box.height - longDecoSize.height * scale) / 2;
  const dpr = window.devicePixelRatio || 1;
  decoLayer.style.left = `${rect.x}px`; decoLayer.style.top = `${rect.y}px`;
  decoLayer.style.width = `${box.width}px`; decoLayer.style.height = `${box.height}px`;
  decoLayer.width = Math.max(1, Math.round(box.width * dpr));
  decoLayer.height = Math.max(1, Math.round(box.height * dpr));
  const ctx = decoLayer.getContext('2d');
  if (!ctx) { hideDecorations(); return; }
  ctx.setTransform?.(dpr, 0, 0, dpr, 0, 0);
  ctx.clearRect(0, 0, box.width, box.height);
  ctx.lineWidth = 1.5; ctx.strokeStyle = '#c2536f';
  for (const d of longDecorations) {
    const x = insetX + d.left * scale, y = insetY + d.top * scale;
    const w = Math.max(2, (d.right - d.left) * scale), h = Math.max(2, (d.bottom - d.top) * scale);
    ctx.strokeRect(x + 0.5, y + 0.5, Math.min(w, box.width - x), Math.min(h, box.height - y));
  }
  decoLayer.hidden = false;
}
function stopViewerDrag() {
  const drag = viewerDrag; viewerDrag = undefined;
  viewport.style.cursor = '';
  if (drag && viewport.hasPointerCapture(drag.id)) viewport.releasePointerCapture(drag.id);
}
viewport.addEventListener('pointerdown', event => {
  if (!ready || committing || viewer.hidden || !fullSize || viewerDrag || event.button !== 0 || event.isPrimary === false || event.target !== viewerImage) return;
  event.preventDefault(); viewport.focus({ preventScroll: true });
  viewport.setPointerCapture(event.pointerId);
  viewerDrag = { id: event.pointerId, x: event.clientX, y: event.clientY };
  viewport.style.cursor = 'grabbing';
});
viewport.addEventListener('pointermove', event => {
  if (!viewerDrag || viewerDrag.id !== event.pointerId) return;
  if ((event.buttons & 1) === 0) { stopViewerDrag(); return; }
  event.preventDefault();
  // Incremental deltas keep wheel movement and scroll-edge clamping from pulling the image back to an old anchor.
  viewport.scrollLeft = Math.max(0, viewport.scrollLeft + viewerDrag.x - event.clientX);
  viewport.scrollTop = Math.max(0, viewport.scrollTop + viewerDrag.y - event.clientY);
  viewerDrag.x = event.clientX; viewerDrag.y = event.clientY;
});
for (const name of ['pointerup', 'pointercancel', 'lostpointercapture']) viewport.addEventListener(name, event => {
  if (viewerDrag?.id === event.pointerId) stopViewerDrag();
});
window.addEventListener?.('blur', stopViewerDrag);
function setZoom(value, reset = false) {
  stopViewerDrag();
  if (!fullSize) return;
  const old = zoom, cx = (viewport.scrollLeft + viewport.clientWidth / 2) / old,
    cy = (viewport.scrollTop + viewport.clientHeight / 2) / old;
  zoom = Math.max(.05, Math.min(4, value));
  viewerImage.style.width = `${fullSize.width * zoom}px`;
  viewerImage.style.height = `${fullSize.height * zoom}px`;
  zoomLabel.textContent = `${Math.round(zoom * 100)}%`;
  zoomOut.disabled = zoom <= .05; zoomIn.disabled = zoom >= 4;
  viewport.scrollLeft = reset ? 0 : Math.max(0, cx * zoom - viewport.clientWidth / 2);
  viewport.scrollTop = reset ? 0 : Math.max(0, cy * zoom - viewport.clientHeight / 2);
}
function fitWidth() { if (fullSize) setZoom(Math.min(1, (viewport.clientWidth - 32) / fullSize.width), true); }
function closeViewer() {
  if (viewer.hidden || committing) return;
  stopViewerDrag();
  ++viewerEpoch;
  viewer.hidden = true;
  toolbar.style.zIndex = '';
  hint.textContent = previousHint;
  placeToolbar();
  longPreview.focus();
  drawDecorations();
}
async function openViewer() {
  if (editorDocument) return openEditor();
  if (!longToken || committing || !viewer.hidden) return;
  const epoch = ++viewerEpoch, token = longToken;
  previousHint = hint.textContent;
  viewer.hidden = false;
  hideDecorations();
  fitPanelToScreen(viewer);
  toolbar.style.zIndex = '5';
  toolbar.style.left = `${Math.max(6, innerWidth - toolbar.offsetWidth - 16)}px`;
  toolbar.style.top = `${Math.max(6, innerHeight - toolbar.offsetHeight - 12)}px`;
  if (desktopMode) {
    const area = hostScreen();
    toolbar.style.left = `${Math.max(area.x + 6, area.right - toolbar.offsetWidth - 16)}px`;
    toolbar.style.top = `${Math.max(area.y + 6, area.bottom - toolbar.offsetHeight - 12)}px`;
  }
  viewerStatus.textContent = '正在读取原尺寸长图…尚未保存';
  for (const button of [zoomIn, zoomOut, zoomFit, zoomOriginal]) button.disabled = true;
  try {
    if (loadedToken !== token) {
      const result = await window.selection.previewImage(token);
      if (epoch !== viewerEpoch || token !== longToken) return;
      viewerImage.src = result.dataUrl;
      await viewerImage.decode();
      if (epoch !== viewerEpoch || token !== longToken) return;
      fullSize = { width: result.width, height: result.height }; loadedToken = token;
    }
    for (const button of [zoomIn, zoomOut, zoomFit, zoomOriginal]) button.disabled = false;
    fitWidth();
    viewerStatus.textContent = `${longWarning ? `仅保留已接部分：${longWarning} · ` : ''}按住图片拖动 · 滚轮查看 · Ctrl＋滚轮缩放 · Esc 返回 · 尚未保存`;
    viewport.focus();
  } catch (error) {
    if (epoch !== viewerEpoch || token !== longToken) return;
    viewerStatus.textContent = `原图未能打开：${error.message} · 可返回后重试，仍可保存或复制`;
  }
}
zoomIn.addEventListener('click', () => setZoom(zoom * 1.25));
zoomOut.addEventListener('click', () => setZoom(zoom / 1.25));
zoomFit.addEventListener('click', fitWidth);
zoomOriginal.addEventListener('click', () => setZoom(1));
document.querySelector('#viewer-close').addEventListener('click', closeViewer);
retake.addEventListener('click', () => { if (!committing && !editLocked()) clearSelection('retake'); });
let scrollEpoch = 0;
let origin;
let rect;
let pointerId;
let windowFrame, windowRegions = [], hoverCandidate, candidateDown;
// A late MSAA detail result is only queued here. Applying it straight away would let a click
// pick a region the user never saw hovered, so the visible fallback stays authoritative until a
// fresh pointer move adopts the new table.
let pendingWindowRegionDetail, pendingWindowRegionsBase, pendingVisualPanels, pendingVisualControls;
let visualPanels = [], visualControls = [];
// The page goes away with the selection window: stop the frame worker with it.
if (typeof window !== 'undefined' && typeof window.addEventListener === 'function') {
  window.addEventListener('pagehide', () => stopControlWorker());
}
function projectWindowRegion(r) {
  const f = windowFrame;
  if (!f || !(f.width > 0 && f.height > 0)) return undefined;
  const x = Math.max(r.x, f.x), y = Math.max(r.y, f.y);
  const right = Math.min(r.x + r.width, f.x + f.width), bottom = Math.min(r.y + r.height, f.y + f.height);
  if (right <= x || bottom <= y) return undefined;
  return {x:(x-f.x)*innerWidth/f.width,y:(y-f.y)*innerHeight/f.height,width:(right-x)*innerWidth/f.width,height:(bottom-y)*innerHeight/f.height};
}
const containsPoint = (r,p) => r && p.x >= r.x && p.y >= r.y && p.x < r.x+r.width && p.y < r.y+r.height;
function candidateAt(p, shift) {
  if (shift || rect || longToken || editorDocument) return undefined;
  // Z order first; never search a lower window's client through an occluding outer frame.
  for (const [index, row] of windowRegions.entries()) {
    const bounds = projectWindowRegion(row.bounds);
    if (!containsPoint(bounds,p)) continue;
    // Our own windows (settings page, parent selection page) occlude what is behind them but are never selectable.
    if (row.blocked) return undefined;
    // Element regions win over the plain client area: the smallest rectangle containing the
    // point is the control under the cursor, not the whole window.
    const regions = row.regions || [], panels = visualPanels[index] || [], controls = visualControls[index] || [];
    if (regions.length || panels.length || controls.length) {
      let best, bestArea = Infinity;
      for (const region of [...regions, ...panels, ...controls]) {
        const projected = projectWindowRegion(region);
        if (!containsPoint(projected,p)) continue;
        const area = projected.width * projected.height;
        if (area < bestArea) { bestArea = area; best = projected; }
      }
      if (best) return best;
    }
    const client = row.client && projectWindowRegion(row.client);
    const different = client && ['x','y','width','height'].some(k => Math.abs(client[k]-bounds[k]) >= 2);
    return different && containsPoint(client,p) ? client : bounds;
  }
}
function sameRegionRect(a, b) { return Boolean(a && b) && ['x', 'y', 'width', 'height'].every(key => a[key] === b[key]); }
function applyWindowRegionDetailPatch(patches) {
  if (!Array.isArray(patches) || patches.length > 2) return false;
  const indexes = new Set(), next = windowRegions.slice(), additions = [];
  let total = windowRegions.reduce((sum, row) => sum + (Array.isArray(row.regions) ? row.regions.length : 0), 0);
  for (const patch of patches) {
    if (!patch || typeof patch !== 'object' || Array.isArray(patch) || Object.keys(patch).sort().join(',') !== 'bounds,client,index,regions' ||
        !Number.isSafeInteger(patch.index) || patch.index < 0 || patch.index >= windowRegions.length || indexes.has(patch.index)) return false;
    indexes.add(patch.index);
    const row = windowRegions[patch.index];
    if (!row || row.blocked === true || !sameRegionRect(row.bounds, patch.bounds) ||
        !(row.client === null ? patch.client === null : sameRegionRect(row.client, patch.client)) ||
        !Array.isArray(patch.regions) || patch.regions.length > 128) return false;
    const container = row.client || row.bounds, existing = new Set((row.regions || []).map(r => `${r.x},${r.y},${r.width},${r.height}`));
    const seen = new Set(), added = [];
    for (const region of patch.regions) {
      if (!region || typeof region !== 'object' || Array.isArray(region) || Object.keys(region).sort().join(',') !== 'height,width,x,y' ||
          !['x', 'y', 'width', 'height'].every(key => Number.isSafeInteger(region[key])) || region.width < 8 || region.height < 8 ||
          region.x < container.x || region.y < container.y || region.x + region.width > container.x + container.width || region.y + region.height > container.y + container.height) return false;
      // The whole client area is the fallback rectangle, never a new candidate.
      if (sameRegionRect(region, container)) return false;
      const key = `${region.x},${region.y},${region.width},${region.height}`;
      if (existing.has(key) || seen.has(key)) return false;
      seen.add(key); added.push({ ...region });
    }
    if ((row.regions?.length || 0) + added.length > 128 || total + added.length > 256) return false;
    total += added.length;
    additions.push({ index: patch.index, regions: added });
  }
  for (const update of additions) next[update.index] = { ...next[update.index], regions: [...(next[update.index].regions || []), ...update.regions] };
  windowRegions = next;
  return additions.length > 0;
}
// Windows that may be sampled for visual candidates: visible, not clipped, and not covered by
// another window, so a neighbour's border cannot become a candidate for this one.
function visualSampleWindows() {
  const frame = windowFrame;
  if (!frame) return [];
  const overlap = (a, b) => Math.max(0, Math.min(a.x + a.width, b.x + b.width) - Math.max(a.x, b.x)) *
    Math.max(0, Math.min(a.y + a.height, b.y + b.height) - Math.max(a.y, b.y));
  const list = [];
  for (const [index, row] of windowRegions.entries()) {
    if (row.blocked) continue;
    const client = row.client || row.bounds;
    const x = Math.max(client.x, frame.x), y = Math.max(client.y, frame.y);
    const r = { x, y, width: Math.min(client.x + client.width, frame.x + frame.width) - x,
      height: Math.min(client.y + client.height, frame.y + frame.height) - y };
    const area = r.width * r.height;
    if (r.width < 320 || r.height < 210 || area < client.width * client.height * 0.98) continue;
    if (desktopMode && !desktopPhysicalScreens.some(s => overlap(r, { ...s, x: s.x + frame.x, y: s.y + frame.y }) === area)) continue;
    if (windowRegions.slice(0, index).some(other => overlap(r, other.bounds) > area * 0.1)) continue;
    list.push({ index, rect: r });
    if (list.length === 2) break;
  }
  return list;
}
// Draw one window region into a bounded sample (long edge 768) and return its pixels.
function sampleWindow(rect) {
  const frame = windowFrame;
  const canvas = document.createElement('canvas');
  const ctx = canvas.getContext('2d', { willReadFrequently: true });
  if (!ctx) return null;
  const scale = Math.min(1, 768 / Math.max(rect.width, rect.height));
  const w = Math.round(rect.width * scale), h = Math.round(rect.height * scale);
  canvas.width = w; canvas.height = h;
  const sx = surfaceWidth() / frame.width, sy = surfaceHeight() / frame.height;
  try {
    ctx.drawImage(surface(), (rect.x-frame.x)*sx, (rect.y-frame.y)*sy, rect.width*sx, rect.height*sy, 0, 0, w, h);
    return { data: ctx.getImageData(0, 0, w, h).data, w, h };
  } catch {
    return null; // A failed sample must not discard other windows' results.
  } finally {
    // Release the sample canvas backing store as soon as the pixels are read.
    canvas.width = 0; canvas.height = 0;
  }
}
// Map a sample space box back to screen space.
function sampleBoxToScreen(box, rect, w, h) {
  const x = Math.round(box.x*rect.width/w), y = Math.round(box.y*rect.height/h);
  return { x: rect.x+x, y: rect.y+y, width: Math.round((box.x+box.width)*rect.width/w)-x,
    height: Math.round((box.y+box.height)*rect.height/h)-y };
}
// Use the frozen frame. Skip clipped or substantially covered windows so another
// window's borders cannot become separator candidates for this one. Panels and controls
// share one sample per candidate: the synchronous panel detector only reads the pixels,
// then the same buffer is transferred to the worker (no pixel cache, nothing returned).
function findVisualCandidates() {
  const detectPanel = globalThis.detectPanelRegions, frame = windowFrame;
  if (!frame || frame.width < 1 || frame.height < 1 || !surfaceWidth() || !surfaceHeight()) return;
  const panelsSupported = typeof detectPanel === 'function';
  const controlsSupported = typeof Worker === 'function';
  if (!panelsSupported && !controlsSupported) return;
  const windows = visualSampleWindows();
  if (!windows.length) return;   // no candidates: no worker, no sampling
  const panels = panelsSupported ? [] : null;
  let worker = null, workerStopped = false, next = 0;
  const step = () => {
    if (worker && worker !== controlWorker) { workerStopped = true; worker = null; }
    const { index, rect } = windows[next++];
    const sample = sampleWindow(rect);
    if (sample) {
      if (panels) {
        try {
          const boxes = detectPanel(sample.data, sample.w, sample.h);
          if (Array.isArray(boxes)) panels[index] = boxes.map(box => sampleBoxToScreen(box, rect, sample.w, sample.h));
        } catch { /* panel failure leaves this window to MSAA and controls */ }
      }
      if (controlsSupported && !workerStopped && sample.data && sample.data.buffer && sample.data.length) {
        try {
          if (!worker) worker = ensureControlWorker();
          if (worker) {
            const id = ++controlRequestId;
            controlRequests.set(id, { index, rect, w: sample.w, h: sample.h });
            try {
              // The sample buffer moves to the worker instead of being copied.
              worker.postMessage({ id, width: sample.w, height: sample.h, buffer: sample.data.buffer }, [sample.data.buffer]);
            } catch { controlRequests.delete(id); }
          }
        } catch { /* worker creation or hand-off failure keeps panels */ }
      }
    }
    if (next < windows.length) setTimeout(step, 0);
    else if (panels) pendingVisualPanels = panels;
  };
  // First candidate runs in the caller's tick (same as the old panel pass); further ones yield.
  step();
}
// Control sized rectangles (inputs, cards) from the same frozen frame: a window may have no
// accessibility provider at all. The geometry work runs in a worker, so the renderer keeps
// answering pointer events while it happens.
let controlWorker = null;
const controlRequests = new Map();
const controlBoxes = {};
let controlRequestId = 0;
function stopControlWorker() {
  if (controlWorker) { try { controlWorker.terminate(); } catch { /* already gone */ } }
  controlWorker = null;
  controlRequests.clear();
}
function ensureControlWorker() {
  if (controlWorker) return controlWorker;
  if (typeof Worker !== 'function') return null;
  try {
    const worker = new Worker('./control-regions-worker.js');
    worker.onmessage = event => {
      const { id, boxes } = event.data || {};
      const request = controlRequests.get(id);
      if (!request) return;
      controlRequests.delete(id);
      if (!Array.isArray(boxes) || !boxes.length) return;
      const { index, rect, w, h } = request;
      controlBoxes[index] = boxes.map(box => sampleBoxToScreen(box, rect, w, h));
      // Only queued here: the rectangles are adopted by the next eligible pointer move.
      pendingVisualControls = { ...controlBoxes };
    };
    // A worker that dies must not take the selection with it: the panel and MSAA paths stay.
    worker.onerror = worker.onmessageerror = stopControlWorker;
    controlWorker = worker;
  } catch { controlWorker = null; }
  return controlWorker;
}
// 选框几何缓存：坐标没变就不重复写 style（拖动 pointermove 密集时省掉无效 DOM 写入）。
let paintedBox = null;
function writeBoxGeometry(r) {
  const p = paintedBox;
  if (p && p.x === r.x && p.y === r.y && p.width === r.width && p.height === r.height) return;
  box.style.left = `${r.x}px`; box.style.top = `${r.y}px`;
  box.style.width = `${r.width}px`; box.style.height = `${r.height}px`;
  paintedBox = { x: r.x, y: r.y, width: r.width, height: r.height };
}
function paintSelection(r) {
  writeBoxGeometry(r);
}
function clearCandidates() {
  document.body.classList.remove('window-hover');
  hoverCandidate = candidateDown = undefined;
  // 只在没有已固定选区时复位提示：固定框、长图与保存中的提示不能被预览态覆盖。
  if (!rect) { box.hidden = true; veil.hidden = false; toolbar.hidden = true; hint.textContent = initialHint; }
}
function hoverAt(event) {
  hoverCandidate = candidateAt(point(event),event.shiftKey);
  document.body.classList.toggle('window-hover', Boolean(hoverCandidate));
  if (rect) return;
  box.hidden = !hoverCandidate;
  // 预览期间始终保留蒙版：全屏候选的屏外阴影会被裁掉，靠蒙版与内侧描边才看得见。
  veil.hidden = false;
  toolbar.hidden = true;
  if (hoverCandidate) { paintSelection(hoverCandidate); hint.textContent = HOVER_HINT; }
  else hint.textContent = event.shiftKey ? 'Shift 手动框选' : initialHint;
}
let dragMode;
let dragRect;
let ready = false;
let committing = false;
// 成图退出确认：结果回来前锁住按钮与手势；保留时原草稿/标注/预览都不动。
let exitPending = false;
// GIF 录制：只有用户点按钮后才让主进程开始实时采屏；本页不碰录制窗口，也不做直播预览。
let recording = false;
// 视频录制准备中（工具条已收起、在等浮条上点「开始」）：Esc 等同浮条上的「取消」。
let videoPreparing = false;
// 圆角复制开关：只对普通 raw 成图有效；长图/编辑文档隐藏且永不传 true。
// 初始勾选状态跟设置里的「截图默认带圆角」走；用户当次改过就只影响当次。
let roundedDefault = false;
let rounded = false;
// 当前成图的收藏状态：换框、收到新长图、清空选择时归零；改组/取消都按这个历史 id 走。
let favoriteState = { id: 0, favorite: false, groups: [] };
let favoriteGroups = [];
let favoriteMenuOpen = false;
let favoriteBusy = false;
let favoriteQuickTipVisible = false;
let favoriteQuickTipSeenInMemory = false;
const favoriteQuickTipKey = 'jiegetu.selection.favorite-quick-tip.v4';
// 另存菜单（保存旁的箭头）：与收藏分组菜单互斥，开时只由脚本切 hidden。
let saveMenuOpen = false;
// 收藏请求代次：换选区/清框/换圆角后旧回包一律作废，不得把状态或退出套到新选区上。
let favoriteEpoch = 0;
let favoriteNewOpen = false;
let favoriteDraft = '';
let favoriteError = '';
// 跨屏普通截图：一扇窗盖住整组屏。屏幕矩形只用来把控件留在真实屏幕上，不参与取图坐标。
let desktopMode = false;
let desktopFrame;
let desktopPhysicalScreens;
let desktopScreens;
const CROSS_SCROLL_MESSAGE = '跨屏选区仅支持普通截图';
const RECORD_CROSS_MESSAGE = 'GIF 录制仅支持单屏内的选区';
const DESKTOP_PANEL_MIN = { width: 320, height: 240 };
let initialHint = '拖动框选 · Esc 退出';
// 命中候选时的提示：说清自动选区、点击固定、拖动重选与 Shift 手动。
const HOVER_HINT = '自动选区 · 点击固定 · 拖动重选 · Shift 手动 · Esc 退出';
const point = event => ({ x: Math.max(0, Math.min(innerWidth, event.clientX)),
  y: Math.max(0, Math.min(innerHeight, event.clientY)) });
const dimensions = () => `${Math.round(rect.width * pixelWidth() / innerWidth)} × ${Math.round(rect.height * pixelHeight() / innerHeight)} 像素`;
function releasePointer() {
  const released = pointerId;
  pointerId = undefined;
  if (released !== undefined && document.body.hasPointerCapture(released)) document.body.releasePointerCapture(released);
}
function setReboxFocus(which) {
  reboxFocus = which === 'discard' ? 'discard' : 'keep';
  const node = reboxFocus === 'discard' ? reboxDiscard : reboxKeep;
  node?.focus?.();
}
function placeReboxConfirm() {
  if (!reboxConfirm) return;
  // 跨屏选区窗盖住整组屏幕：遮罩仍全屏拦截，面板靠遮罩 padding 收敛到宿主屏内居中。
  if (!desktopMode || !desktopScreens?.length) { reboxConfirm.style.padding = ''; return; }
  const host = hostScreen() || largestScreen();
  if (!host) { reboxConfirm.style.padding = ''; return; }
  const edge = 16;
  const top = Math.max(0, host.y) + edge, left = Math.max(0, host.x) + edge;
  const right = Math.max(0, innerWidth - host.right) + edge, bottom = Math.max(0, innerHeight - host.bottom) + edge;
  reboxConfirm.style.padding = `${top}px ${right}px ${bottom}px ${left}px`;
}
function openReboxConfirm() {
  if (reboxConfirmOpen || !reboxConfirm) return false;
  reboxConfirmOpen = true;
  reboxReturnFocus = document.activeElement || longPreview;
  reboxConfirm.hidden = false;
  placeReboxConfirm();
  setReboxFocus('keep');
  return true;
}
function closeReboxConfirm(restoreFocus) {
  if (!reboxConfirmOpen) return;
  reboxConfirmOpen = false;
  if (reboxConfirm) { reboxConfirm.hidden = true; reboxConfirm.style.padding = ''; }
  const target = reboxReturnFocus;
  reboxReturnFocus = null;
  if (restoreFocus) {
    const node = target && typeof target.focus === 'function' ? target : longPreview;
    node?.focus?.();
  }
}
function discardRebox() {
  if (!reboxConfirmOpen) return;
  closeReboxConfirm(false);
  clearSelection('retake');
}
function clearSelection(dismissSource) {
  closeReboxConfirm(false);
  clearCandidates();
  resetFavorite();
  if (editorDocument) return discardEditorAndClear(dismissSource);
  diagnostic('selection-dismiss', { dismissSource, hasLongImage: Boolean(longToken), hasRect: Boolean(rect), accepted: true });
  stopViewerDrag();
  closeViewer();
  ++viewerEpoch;
  fullSize = loadedToken = undefined;
  viewerImage.src = '';
  retake.hidden = true;
  longWarning = '';
  longPreview.alt = '点击放大查看已接长图';
  origin = undefined;
  dragMode = undefined;
  dragRect = undefined;
  rect = undefined;
  longToken = undefined;
  rounded = roundedDefault; syncRounded();
  longPreview.hidden = true;
  longDecorations = []; longDecoSize = null; hideDecorations();
  releasePointer();
  box.hidden = true;
  veil.hidden = false;
  toolbar.hidden = true;
  document.body.style.cursor = 'crosshair';
  hint.textContent = initialHint;
  if (desktopMode) { syncLongCaptureState(); placeDesktopChrome(); }
  updateActions();
}
function placeToolbar() {
  toolbar.hidden = false;
  const width = toolbar.offsetWidth;
  const height = toolbar.offsetHeight;
  // 单屏时 area 就是整个视口，和原来的 6px 边距完全一致；跨屏时收紧到宿主屏，不画进两屏之间的黑洞。
  const area = hostScreen() ?? { x: 0, y: 0, right: innerWidth, bottom: innerHeight };
  const left = Math.max(area.x + 6, Math.min(area.right - width - 6, rect.x + rect.width - width));
  const below = rect.y + rect.height + 10;
  const top = Math.max(area.y + 6, Math.min(area.bottom - height - 6,
    below + height <= area.bottom - 6 ? below : rect.y - height - 10));
  toolbar.style.left = `${left}px`;
  toolbar.style.top = `${top}px`;
  placeDesktopChrome();
  updateActions();
}

// 原始物理矩形（相对 union 原点）→ 控件用 CSS 投影；视口变化后重算，不缓存旧比例。
function remapDesktopScreens() {
  if (!desktopMode || !desktopFrame || !desktopPhysicalScreens?.length) return;
  desktopScreens = mapDesktopScreens(desktopFrame, desktopPhysicalScreens);
}
function mapDesktopScreens(frame, screens) {
  // 物理 union → 本页 CSS：只做比例映射，保留小数（取整会把控件推出真实屏幕边界）。
  if (!frame || !(frame.width > 0) || !(frame.height > 0) || !Array.isArray(screens) || screens.length === 0) {
    throw new Error('跨屏屏幕信息缺失');
  }
  const sx = innerWidth / frame.width; const sy = innerHeight / frame.height;
  return screens.map(screen => ({ x: screen.x * sx, y: screen.y * sy, width: screen.width * sx, height: screen.height * sy,
    right: (screen.x + screen.width) * sx, bottom: (screen.y + screen.height) * sy }));
}
// 只有完全落在一块屏上的选框才能接长图：按 core/coordinates 的 toPixels 同款 round 左右端点换成物理像素，
// 再要求恰好一块物理屏包住它。边跨 1 像素、屏间空洞、两屏重复覆盖一律拒绝，也不替用户裁框。
function crossScreenSelection() {
  if (!desktopMode || !rect || !desktopFrame || !desktopPhysicalScreens?.length) return false;
  const scaleX = desktopFrame.width / innerWidth, scaleY = desktopFrame.height / innerHeight;
  const left = Math.round(rect.x * scaleX), top = Math.round(rect.y * scaleY);
  const right = Math.round((rect.x + rect.width) * scaleX), bottom = Math.round((rect.y + rect.height) * scaleY);
  if (!(right > left && bottom > top)) return false;
  const owners = desktopPhysicalScreens.filter(screen => screen.x <= left && screen.y <= top &&
    screen.x + screen.width >= right && screen.y + screen.height >= bottom);
  return owners.length !== 1;
}
// 滚轮、↑↓、startScrolling 和长截图提示条统一读这一个状态，拖动/缩放/重框后都能回切。
function syncLongCaptureState() {
  if (desktopMode) document.body.classList.toggle('desktop-cross-selection', crossScreenSelection());
  // 跨屏/单屏切换时录制资格也跟着变，不能等下一次拖框才刷新按钮。
  updateActions();
}
// 录制资格：只要普通、已固定、单屏内的矩形；成图/编辑/长截/录制/忙都不行。
function canRecordGif() {
  return Boolean(ready && !committing && !recording && !editorLoading && !editLocked() && !origin &&
    rect && rect.width >= 2 && rect.height >= 2 && !longToken && !editorDocument && viewer.hidden && !crossScreenSelection());
}
// 录制按钮只跟这套资格走，不改动保存/复制/编辑各自的分工。
function updateActions() {
  // 长图与编辑稿不能转录制：收起录屏按钮，别留看起来能点的空控件。
  const noRecord = Boolean(editorDocument || longToken);
  if (recordGif) { recordGif.hidden = noRecord; recordGif.disabled = noRecord || !canRecordGif(); }
  if (recordVideo) { recordVideo.hidden = noRecord; recordVideo.disabled = noRecord || !canRecordGif(); }
  // 圆角开关只对普通 raw 成图开放；已有编辑文档或长图预览时收起。
  if (copyRounded) copyRounded.hidden = noRecord;
  syncFavoriteUI();
  // 忙碌、工具栏收起或选区不可用时，另存菜单不能还开着。
  if (saveMenuOpen && (toolbar.hidden || !canOpenSaveMenu())) closeSaveMenu(false);
}
function syncRounded() {
  if (copyRounded) copyRounded.setAttribute('aria-pressed', rounded ? 'true' : 'false');
}
syncRounded();
// —— 收藏：星本体收/取，箭头开多选分组菜单（可新建分组） ——
function favoriteNames() { return favoriteState.groups.map(group => group.name).join('、'); }
function canFavorite() {
  return Boolean(ready && !committing && !exitPending && !recording && !videoPreparing && !editorLoading && !editLocked() && !origin &&
    rect && rect.width >= 2 && rect.height >= 2 && !editorDocument);
}
function favoriteMessage(error) {
  const text = String(error?.message || error || '请重试');
  return text.replace(/^Error invoking remote method '[^']+':\s*(?:Error:\s*)?/, '');
}
function favoriteStatusText() {
  const names = favoriteNames();
  return names ? `已收藏 · ${names}` : '已收藏 · 默认分组';
}
function syncFavoriteUI() {
  if (!favoriteBtn) return;
  if (favoriteLabel) favoriteLabel.textContent = favoriteState.favorite ? '已收藏' : '收藏';
  favoriteBtn.setAttribute('aria-pressed', favoriteState.favorite ? 'true' : 'false');
  const names = favoriteNames();
  favoriteBtn.title = favoriteState.favorite
    ? (names ? `已收藏 · 分组：${names}；左键取消收藏；右键保留当前收藏并退出截图` : '已收藏 · 在默认分组；左键取消收藏；右键保留当前收藏并退出截图')
    : '左键收藏；右键收藏到默认分组并退出截图（不复制）；箭头可选分组';
  const locked = !canFavorite() || favoriteBusy;
  favoriteBtn.disabled = locked;
  if (favoriteMore) {
    favoriteMore.disabled = locked;
    favoriteMore.setAttribute('aria-expanded', favoriteMenuOpen ? 'true' : 'false');
  }
}
function applyFavoriteState(next) {
  if (!next || typeof next !== 'object' || !next.id) return false;
  const groups = Array.isArray(next.groups) ? next.groups : [];
  favoriteState = {
    id: Number(next.id),
    favorite: Boolean(next.favorite),
    groups: groups.map(group => ({ id: Number(group.id), name: String(group.name || '') })),
  };
  return true;
}
function resetFavorite() {
  favoriteEpoch += 1;
  closeFavoriteMenu();
  // 换框、清框、换圆角都是一张新图：另存菜单一并收起，不留到新选区上。
  closeSaveMenu(false);
  favoriteState = { id: 0, favorite: false, groups: [] };
  favoriteNewOpen = false;
  favoriteDraft = '';
  favoriteError = '';
  favoriteBusy = false;
  syncFavoriteUI();
}
// 圆角开关换了就是另一张成图：上一张的收藏状态和分组菜单一起归零。
function toggleRounded() {
  rounded = !rounded;
  syncRounded();
  resetFavorite();
}
function favoriteInside(target) {
  if (target === favoriteBtn || target === favoriteMore) return true;
  return Boolean(favoritePanel && typeof favoritePanel.contains === 'function' && favoritePanel.contains(target));
}
function closeFavoriteMenu() {
  if (!favoriteMenuOpen) return;
  favoriteMenuOpen = false;
  favoriteNewOpen = false;
  favoriteQuickTipVisible = false;
  favoriteDraft = '';
  favoriteError = '';
  if (favoritePanel) {
    favoritePanel.hidden = true;
    favoritePanel.textContent = '';
  }
  if (favoriteMore) favoriteMore.setAttribute('aria-expanded', 'false');
}
// —— 另存并复制菜单：放在保存按钮旁的箭头里，与收藏分组菜单互斥 ——
function saveMenuItems() {
  if (!saveMenu || typeof saveMenu.querySelectorAll !== 'function') return [];
  return Array.from(saveMenu.querySelectorAll('[role="menuitem"]')).filter(item => !item.hidden && !item.disabled);
}
function saveMenuInside(target) {
  if (!target) return false;
  if (target === saveMore || (saveMore && typeof saveMore.contains === 'function' && saveMore.contains(target))) return true;
  return Boolean(saveMenu && typeof saveMenu.contains === 'function' && saveMenu.contains(target));
}
function canOpenSaveMenu() {
  return Boolean(ready && !committing && !exitPending && !recording && !videoPreparing && !editorLoading && !editLocked() && !origin &&
    rect && rect.width >= 2 && rect.height >= 2 && !save.disabled && !(saveMore && saveMore.disabled));
}
// 默认在整条工具条上方、右沿对齐箭头；上方放不下翻到整条下方，下方更挤就仍留上方；横向夹回屏内。
// 跨屏时同样只留在宿主屏内，不跑进另一块屏或屏间黑洞；工具栏换行时也不会盖住上一排。
function placeSaveMenu() {
  if (!saveMenuOpen || !saveMenu || !saveMore) return;
  if (typeof saveMenu.getBoundingClientRect !== 'function' || typeof saveMore.getBoundingClientRect !== 'function' ||
      typeof toolbar.getBoundingClientRect !== 'function') return;
  const pad = 8, gap = 8;
  const area = hostScreen() ?? { x: 0, y: 0, right: innerWidth, bottom: innerHeight };
  const anchor = saveMore.getBoundingClientRect();
  const bar = toolbar.getBoundingClientRect();
  const width = saveMenu.offsetWidth || anchor.width;
  const height = saveMenu.offsetHeight || 0;
  let top = bar.top - gap - height;
  if (top < area.y + pad) {
    const below = bar.bottom + gap;
    // 下方也放不下时，保留空间更大的一侧。
    if (below + height <= area.bottom - pad || (bar.top - area.y) <= (area.bottom - bar.bottom)) top = below;
    else top = area.y + pad;
  }
  let left = anchor.right - width;
  if (left + width > area.right - pad) left = area.right - pad - width;
  if (left < area.x + pad) left = area.x + pad;
  const host = saveMenu.offsetParent || toolbar;
  const origin = typeof host.getBoundingClientRect === 'function' ? host.getBoundingClientRect() : { left: 0, top: 0 };
  saveMenu.style.left = `${Math.round(left - origin.left)}px`;
  saveMenu.style.top = `${Math.round(top - origin.top)}px`;
}
function openSaveMenu(focusFirst) {
  if (saveMenuOpen || !canOpenSaveMenu()) return;
  // 两个菜单互斥：开另存菜单先收分组菜单，不给同时开两层。
  closeFavoriteMenu();
  saveMenuOpen = true;
  if (saveMenu) { saveMenu.hidden = false; saveMenu.classList.toggle('open', true); }
  if (saveMore) saveMore.setAttribute('aria-expanded', 'true');
  placeSaveMenu();
  if (focusFirst) saveMenuItems()[0]?.focus?.();
}
function closeSaveMenu(refocus) {
  if (!saveMenuOpen) return;
  saveMenuOpen = false;
  if (saveMenu) {
    saveMenu.hidden = true;
    saveMenu.classList.toggle('open', false);
  }
  if (saveMore) {
    saveMore.setAttribute('aria-expanded', 'false');
    if (refocus) saveMore.focus?.();
  }
}
function placeFavoritePanel() {
  if (!favoritePanel || !favoriteMore || typeof favoriteMore.getBoundingClientRect !== 'function') return;
  const anchor = favoriteMore.getBoundingClientRect();
  const panelHeight = favoritePanel.offsetHeight || 200;
  const tipHeight = favoriteQuickTipVisible ? (favoritePanel.querySelector?.('.fav-quick-tip')?.offsetHeight || 0) + 2 : 0;
  const contentHeight = Math.max(0, panelHeight - tipHeight);
  const below = innerHeight - anchor.bottom - 8;
  const flipUp = below < contentHeight + 12 && anchor.top > below;
  favoritePanel.classList.toggle('fav-panel-up', flipUp);
  // 首次说明不参与上下方向判定；若面板连同说明放不下，就在原方向内滚动，避免提示把下拉意外翻成上拉。
  favoritePanel.style.maxHeight = favoriteQuickTipVisible && !flipUp ? `${Math.max(48, Math.min(260, below))}px` : '';
}
function renderFavoriteMenu() {
  if (!favoritePanel) return;
  favoritePanel.textContent = '';
  if (favoriteQuickTipVisible) {
    const quickTip = document.createElement('div');
    quickTip.className = 'fav-quick-tip';
    quickTip.setAttribute('role', 'note');
    const title = document.createElement('strong');
    title.className = 'fav-quick-tip-title';
    title.textContent = '右键星星：快捷收藏并退出截图';
    const makeQuickTipRow = (labelText, actionText) => {
      const row = document.createElement('div');
      row.className = 'fav-quick-tip-row';
      const label = document.createElement('span');
      label.className = 'fav-quick-tip-label';
      label.textContent = labelText;
      const action = document.createElement('span');
      action.className = 'fav-quick-tip-action';
      action.textContent = actionText;
      row.append(label, action);
      return row;
    };
    const note = document.createElement('small');
    note.className = 'fav-quick-tip-note';
    note.textContent = '已收藏时，右键星星保留原分组并退出';
    const dismiss = document.createElement('button');
    dismiss.type = 'button';
    dismiss.className = 'fav-quick-tip-close';
    dismiss.setAttribute('aria-label', '关闭右键收藏提示');
    dismiss.textContent = '×';
    dismiss.addEventListener('click', event => {
      event?.stopPropagation?.();
      favoriteQuickTipVisible = false;
      renderFavoriteMenu();
      favoriteMore?.focus?.();
    });
    quickTip.append(title, makeQuickTipRow('未收藏', '收藏到默认分组'), makeQuickTipRow('分组', '收藏到此组并退出'), note, dismiss);
    favoritePanel.append(quickTip);
  }
  if (!favoriteGroups.length && !favoriteNewOpen) {
    const empty = document.createElement('p');
    empty.className = 'fav-empty';
    empty.textContent = '还没有自定义分组';
    favoritePanel.append(empty);
  }
  for (const group of favoriteGroups) {
    const checked = favoriteState.groups.some(item => item.id === group.id);
    const item = document.createElement('button');
    item.type = 'button';
    item.className = 'fav-item';
    item.setAttribute('role', 'menuitemcheckbox');
    item.setAttribute('aria-checked', checked ? 'true' : 'false');
    item.title = checked ? '再点一下移出此分组；右键收藏到此组并退出截图' : '点一下放进这个分组；右键收藏到此组并退出截图';
    item.addEventListener('contextmenu', event => {
      if (keyboardMenuEvent(event)) return;
      event?.preventDefault?.();
      event?.stopPropagation?.();
      favoriteGroupThenExit(group.id);
    });
    const check = document.createElement('span');
    check.className = 'fav-check';
    check.setAttribute('aria-hidden', 'true');
    const name = document.createElement('span');
    name.className = 'fav-name';
    name.textContent = group.name;
    item.append(check, name);
    item.addEventListener('click', () => toggleFavoriteGroup(group.id));
    favoritePanel.append(item);
  }
  if (favoriteNewOpen) {
    const row = document.createElement('div');
    row.className = 'fav-new';
    const input = document.createElement('input');
    input.type = 'text';
    input.className = 'fav-new-input';
    input.maxLength = 20;
    input.placeholder = '分组名，回车新建';
    input.value = favoriteDraft;
    input.setAttribute('aria-label', '新收藏分组名');
    input.addEventListener('input', () => { favoriteDraft = input.value; });
    input.addEventListener('keydown', event => {
      event.stopPropagation();
      if (event.key === 'Enter') { event.preventDefault(); createFavoriteGroup(input.value); }
      else if (event.key === 'Escape') {
        event.preventDefault();
        favoriteNewOpen = false; favoriteDraft = ''; favoriteError = '';
        renderFavoriteMenu();
        favoriteMore?.focus?.();
      }
    });
    const tip = document.createElement('p');
    tip.className = 'fav-new-tip';
    tip.textContent = favoriteError;
    row.append(input, tip);
    favoritePanel.append(row);
    input.focus();
  } else {
    const adder = document.createElement('button');
    adder.type = 'button';
    adder.className = 'fav-item fav-add';
    adder.setAttribute('role', 'menuitem');
    adder.textContent = '＋ 新建分组…';
    adder.addEventListener('click', () => {
      favoriteNewOpen = true; favoriteDraft = ''; favoriteError = '';
      renderFavoriteMenu();
    });
    favoritePanel.append(adder);
  }
  placeFavoritePanel();
}
async function openFavoriteMenu() {
  if (favoriteMenuOpen || !canFavorite() || favoriteBusy) return;
  // 另存菜单开着时先收它：两层菜单不并存。
  closeSaveMenu(false);
  favoriteMenuOpen = true;
  favoriteNewOpen = false;
  favoriteDraft = '';
  favoriteError = '';
  try {
    const storage = window.localStorage;
    favoriteQuickTipVisible = storage ? storage.getItem(favoriteQuickTipKey) !== '1' : !favoriteQuickTipSeenInMemory;
    if (favoriteQuickTipVisible) {
      favoriteQuickTipSeenInMemory = true;
      storage?.setItem(favoriteQuickTipKey, '1');
    }
  } catch {
    favoriteQuickTipVisible = !favoriteQuickTipSeenInMemory;
    favoriteQuickTipSeenInMemory = true;
  }
  if (favoritePanel) {
    favoritePanel.hidden = false;
    favoritePanel.textContent = '';
  }
  if (favoriteMore) favoriteMore.setAttribute('aria-expanded', 'true');
  try {
    const list = await window.selection.favoriteGroups?.();
    if (list && Array.isArray(list.groups)) favoriteGroups = list.groups;
  } catch { /* 读不到分组就用上一份 */ }
  if (favoriteMenuOpen) renderFavoriteMenu();
}
async function toggleFavorite(options) {
  if (!canFavorite() || favoriteBusy) return false;
  const ensure = Boolean(options && options.ensure === true);
  const epoch = favoriteEpoch;
  favoriteBusy = true;
  syncFavoriteUI();
  try {
    let next;
    if (favoriteState.id) {
      next = await window.selection.favoriteSet(favoriteState.id, ensure ? true : !favoriteState.favorite);
    } else {
      const passRounded = rounded && !longToken;
      next = await window.selection.favoriteCapture({ ...rect }, longToken || '', passRounded);
    }
    if (epoch !== favoriteEpoch) return false;
    if (!applyFavoriteState(next)) throw new Error('收藏没有成功');
    if (ensure && !favoriteState.favorite) throw new Error('收藏没有成功');
    hint.textContent = favoriteState.favorite ? favoriteStatusText() : '已取消收藏 · 图还在剪贴板历史里';
    return true;
  } catch (error) {
    if (epoch !== favoriteEpoch) return false;
    hint.textContent = `收藏没成：${favoriteMessage(error)} · 可重试`;
    return false;
  } finally {
    if (epoch === favoriteEpoch) {
      favoriteBusy = false;
      syncFavoriteUI();
      if (favoriteMenuOpen) renderFavoriteMenu();
    }
  }
}
async function toggleFavoriteGroup(groupId) {
  if (!canFavorite() || favoriteBusy) return;
  const epoch = favoriteEpoch;
  favoriteBusy = true;
  try {
    if (!favoriteState.id) {
      const passRounded = rounded && !longToken;
      const captured = await window.selection.favoriteCapture({ ...rect }, longToken || '', passRounded);
      if (epoch !== favoriteEpoch) return;
      if (!applyFavoriteState(captured)) throw new Error('收藏没有成功');
    }
    const has = favoriteState.groups.some(group => group.id === groupId);
    const nextIds = favoriteState.groups.filter(group => group.id !== groupId).map(group => group.id);
    if (!has) nextIds.push(groupId);
    // 取消最后一个分组就是取消收藏，不再落回「默认分组」：默认分组是没勾过自定义组的收藏，不是取消分组后的去处。
    const next = nextIds.length
      ? await window.selection.favoriteSetGroups(favoriteState.id, nextIds)
      : await window.selection.favoriteSet(favoriteState.id, false);
    if (epoch !== favoriteEpoch) return;
    if (!applyFavoriteState(next)) throw new Error('分组没改成功');
    hint.textContent = favoriteState.favorite ? favoriteStatusText() : '已取消收藏 · 图还在剪贴板历史里';
  } catch (error) {
    if (epoch !== favoriteEpoch) return;
    hint.textContent = `分组没改成功：${favoriteMessage(error)} · 可重试`;
  } finally {
    if (epoch === favoriteEpoch) {
      favoriteBusy = false;
      syncFavoriteUI();
      if (favoriteMenuOpen) renderFavoriteMenu();
    }
  }
}
async function createFavoriteGroup(name) {
  const clean = String(name ?? '').trim();
  if (!clean) {
    favoriteError = '分组名不能为空';
    if (favoriteMenuOpen) renderFavoriteMenu();
    return;
  }
  if (favoriteBusy || !canFavorite()) return;
  const epoch = favoriteEpoch;
  favoriteBusy = true;
  syncFavoriteUI();
  let created = null;
  try {
    const group = await window.selection.favoriteCreateGroup(clean);
    if (!group || !group.id) throw new Error('没收下这个分组名');
    if (epoch !== favoriteEpoch) return;
    created = { id: Number(group.id), name: String(group.name || clean) };
    favoriteGroups = favoriteGroups.filter(item => item.id !== created.id).concat(created);
    if (!favoriteState.id) {
      const passRounded = rounded && !longToken;
      const captured = await window.selection.favoriteCapture({ ...rect }, longToken || '', passRounded);
      if (epoch !== favoriteEpoch) return;
      if (!applyFavoriteState(captured)) throw new Error('收藏没有成功');
    }
    const nextIds = favoriteState.groups.map(item => item.id).filter(id => id !== created.id).concat(created.id);
    const next = await window.selection.favoriteSetGroups(favoriteState.id, nextIds);
    if (epoch !== favoriteEpoch) return;
    if (!applyFavoriteState(next)) throw new Error('分组没改成功');
    favoriteNewOpen = false;
    favoriteDraft = '';
    favoriteError = '';
    hint.textContent = favoriteStatusText();
  } catch (error) {
    if (epoch !== favoriteEpoch) return;
    favoriteError = favoriteMessage(error);
  } finally {
    if (epoch === favoriteEpoch) {
      favoriteBusy = false;
      syncFavoriteUI();
      if (favoriteMenuOpen) renderFavoriteMenu();
    }
  }
}
// click 监听只转交调用，不把事件对象当参数传给 toggleFavorite。
favoriteBtn?.addEventListener('click', () => toggleFavorite());
favoriteMore?.addEventListener('click', () => {
  if (favoriteMenuOpen) closeFavoriteMenu(); else openFavoriteMenu();
});
saveMore?.addEventListener('click', () => {
  if (saveMenuOpen) closeSaveMenu(false); else openSaveMenu(false);
});
// 重框确认：遮罩层拦掉鼠标/滚轮/右键，按钮默认聚焦「保留」，Esc 视为保留并还焦点。
if (reboxConfirm) {
  for (const type of ['pointerdown', 'pointermove', 'pointerup', 'pointercancel', 'mousedown', 'mousemove', 'mouseup', 'dblclick', 'wheel', 'contextmenu']) {
    reboxConfirm.addEventListener(type, event => {
      event?.stopPropagation?.();
      if (type === 'wheel' || type === 'contextmenu') event?.preventDefault?.();
    });
  }
  reboxConfirm.addEventListener('click', event => {
    event?.stopPropagation?.();
    if (event?.target === reboxConfirm) closeReboxConfirm(true);
  });
}
reboxKeep?.addEventListener('click', event => { event?.stopPropagation?.(); closeReboxConfirm(true); });
reboxDiscard?.addEventListener('click', event => { event?.stopPropagation?.(); discardRebox(); });
function overlapArea(area, screen) {
  const width = Math.min(area.x + area.width, screen.right) - Math.max(area.x, screen.x);
  const height = Math.min(area.y + area.height, screen.bottom) - Math.max(area.y, screen.y);
  return width > 0 && height > 0 ? width * height : 0;
}
function largestScreen() {
  return desktopScreens.reduce((best, screen) =>
    (screen.width * screen.height > best.width * best.height ? screen : best), desktopScreens[0]);
}
// 先选与选区交集最大的屏；选区全在黑洞里就退到指针所在屏；都没有就用面积最大的屏。
function hostScreen() {
  if (!desktopMode || !desktopScreens?.length) return undefined;
  if (rect) {
    let found, best = 0;
    for (const screen of desktopScreens) {
      const area = overlapArea(rect, screen);
      if (area > best) { best = area; found = screen; }
    }
    if (found) return found;
  }
  return largestScreen();
}
// 提示条也跟着宿主屏，不跑到另一块屏或中间的黑底上。
function placeDesktopChrome() {
  if (!desktopMode || !desktopScreens?.length) return;
  const host = hostScreen();
  const room = Math.max(160, host.right - host.x - 32);
  hint.style.maxWidth = `${Math.min(room, innerWidth - 32)}px`;
  hint.style.left = `${(host.x + host.right) / 2}px`;
  // 位置走 CSS 变量：长截图提示在 top:18px 时，样式表要能把它往下推开。
  document.body.style.setProperty?.('--hint-top', `${host.y + 18}px`);
  hint.style.transform = 'translateX(-50%)';
  if (!viewer.hidden) fitPanelToScreen(viewer);
}
// 整块面板（预览/编辑）只落在一块真实屏幕上；宿主屏放不下就先选最大那块。
function fitPanelToScreen(node) {
  if (!desktopMode || !desktopScreens?.length || !node) return;
  const host = hostScreen();
  const target = host && host.width >= DESKTOP_PANEL_MIN.width && host.height >= DESKTOP_PANEL_MIN.height ? host : largestScreen();
  node.style.left = `${target.x}px`;
  node.style.top = `${target.y}px`;
  node.style.width = `${target.width}px`;
  node.style.height = `${target.height}px`;
  node.style.right = 'auto';
  node.style.bottom = 'auto';
}
const cursors = { new: 'crosshair', move: 'move', n: 'ns-resize', s: 'ns-resize',
  e: 'ew-resize', w: 'ew-resize', nw: 'nwse-resize', se: 'nwse-resize', ne: 'nesw-resize', sw: 'nesw-resize' };
function hitTest(p) {
  if (!rect || longToken) return 'new';
  const right = rect.x + rect.width, bottom = rect.y + rect.height;
  // 小框也给中间留出移动区，避免两侧命中带把整框占满。
  const marginX = Math.min(8, rect.width / 4), marginY = Math.min(8, rect.height / 4);
  if (p.x < rect.x - marginX || p.x > right + marginX || p.y < rect.y - marginY || p.y > bottom + marginY) return 'new';
  const horizontal = Math.min(Math.abs(p.x - rect.x), Math.abs(p.x - right)) <= marginX
    ? (Math.abs(p.x - rect.x) <= Math.abs(p.x - right) ? 'w' : 'e') : '';
  const vertical = Math.min(Math.abs(p.y - rect.y), Math.abs(p.y - bottom)) <= marginY
    ? (Math.abs(p.y - rect.y) <= Math.abs(p.y - bottom) ? 'n' : 's') : '';
  return vertical + horizontal || 'move';
}
function update(event) {
  const end = point(event), dx = end.x - origin.x, dy = end.y - origin.y;
  if (dragMode === 'new') {
    rect = { x: Math.min(origin.x, end.x), y: Math.min(origin.y, end.y),
      width: Math.abs(dx), height: Math.abs(dy) };
  } else if (dragMode === 'move') {
    rect = { ...dragRect, x: Math.max(0, Math.min(innerWidth - dragRect.width, dragRect.x + dx)),
      y: Math.max(0, Math.min(innerHeight - dragRect.height, dragRect.y + dy)) };
  } else {
    let left = dragRect.x, top = dragRect.y, right = left + dragRect.width, bottom = top + dragRect.height;
    if (dragMode.includes('w')) left = Math.max(0, Math.min(right - 2, left + dx));
    if (dragMode.includes('e')) right = Math.min(innerWidth, Math.max(left + 2, right + dx));
    if (dragMode.includes('n')) top = Math.max(0, Math.min(bottom - 2, top + dy));
    if (dragMode.includes('s')) bottom = Math.min(innerHeight, Math.max(top + 2, bottom + dy));
    rect = { x: left, y: top, width: right - left, height: bottom - top };
  }
  syncLongCaptureState();
  writeBoxGeometry(rect);
  const nextHint = `${dimensions()} · 松手固定 · 右键清框`;
  if (hint.textContent !== nextHint) hint.textContent = nextHint;
}
async function commit(action) {
  if (!ready || committing || exitPending || editorLoading || origin || !rect || rect.width < 2 || rect.height < 2) return;
  clearCandidates();
  stopViewerDrag();
  committing = true;
  lockOutput(true);
  updateActions();
  hint.textContent = action === 'copy' ? '正在复制…' : action === 'save' ? '正在另存并复制…' : '正在保存并复制…';
  // 看长图原图预览时按钮在预览上方，那里也要看到“正在复制…”，否则像点了没反应。
  if (!viewer.hidden) viewerStatus.textContent = hint.textContent;
  try {
    // 编辑文档的成图由主进程向隐藏的编辑窗口取导出结果（同一条合成出口），本页只提交选区与动作。
    // 只在普通 raw 成图且开关打开时带圆角标记；长图/编辑文档永远不带。
    const passRounded = rounded && !longToken && !editorDocument;
    const result = passRounded
      ? await window.selection.commit({ ...rect }, action, longToken, undefined, true)
      : await window.selection.commit({ ...rect }, action, longToken);
    if (result?.canceled) {
      committing = false;
      lockOutput(false);
      updateActions();
      hint.textContent = result.message || '已取消保存 · 成图保留，可重新保存或复制';
      if (!viewer.hidden) viewerStatus.textContent = hint.textContent;
      return;
    }
    if (!result?.ok) {
      committing = false;
      lockOutput(false);
      updateActions();
      // 部分成功也要说清楚：主进程给的消息里已带“已保存到…／已复制…”，不笼统说失败。
      hint.textContent = `${result?.message || result?.errors?.join('；') || '操作未完成，请重试'} · 可重试`;
      if (!viewer.hidden) viewerStatus.textContent = hint.textContent;
      return;
    }
  } catch (error) {
    committing = false;
    lockOutput(false);
    updateActions();
    hint.textContent = `未完成：${error.message} · 可重试保存或复制`;
    if (!viewer.hidden) viewerStatus.textContent = hint.textContent;
  } finally {
    // The frame worker has no work left once the selection is committed.
    stopControlWorker();
  }
}
// 成图退出确认：已有成图或编辑文档时，右键和 Esc 不再被忽略，也不再直接丢弃，
// 而是交给主进程弹一次确认。结果回来前锁住按钮与手势；保留时草稿、标注与预览都原样留着，不 reset。
async function requestExit(source) {
  if (exitPending || committing || editLocked()) return false;
  const token = editorDocument?.token ?? longToken;
  if (!token) return false;
  exitPending = true;
  lockOutput(true);
  updateActions();
  try {
    const exited = await window.selection.requestExit(token, source);
    if (exited !== true) hint.textContent = editorDocument
      ? '已保留成图与批注 · 保存或复制成功后退出；重来请点「重新框选」'
      : '已保留长图 · 保存或复制成功后退出 · 右键重框';
    return exited === true;
  } catch (error) {
    hint.textContent = `退出没能确认：${error.message} · 成图与批注仍保留`;
    return false;
  } finally {
    exitPending = false;
    // 退出成功时窗口已销毁，这里重写按钮无副作用；提交中则留给 commit 自己收尾。
    if (!committing) lockOutput(false);
    updateActions();
  }
}
// 冻结帧像素预算与 Go 侧采集上限一致（captureMaxPixels 3600 万像素，RGBA 每像素 4 字节）：
// 预期字节数只从受信的窗口/预览尺寸算出，非整数或不落在预算内直接拒绝，不拿它去分配内存。
const FRAME_MAX_PIXELS = 36000000;
const FRAME_MAX_BYTES = FRAME_MAX_PIXELS * 4;
function frameByteLength(pixelW, pixelH) {
  if (!Number.isInteger(pixelW) || !Number.isInteger(pixelH) || pixelW < 1 || pixelH < 1) return -1;
  if (pixelW > FRAME_MAX_PIXELS / pixelH) return -1;
  return pixelW * pixelH * 4;
}
// 读冻结帧响应体：分块读能记下第一块什么时候到、一共几块（只记数字），
// 读不到分块能力就退回整块 arrayBuffer。
// 预期字节数已知时不再囤 parts：分块直接填一块定长数组，省掉把各块再整体拷一遍；
// 首块恰好整帧且视图正好铺满底层 buffer 时连这一块都不拷，直接交原 ArrayBuffer，
// 但仍要把余流读完，后面再冒字节就按长短错拒绝。
async function readFrameBody(response, timing, startedAt, now, expectedBytes) {
  const reader = response.body?.getReader?.();
  if (!reader) return response.arrayBuffer();
  if (!Number.isInteger(expectedBytes) || expectedBytes <= 0 || expectedBytes > FRAME_MAX_BYTES) throw new Error('冻结帧尺寸无效');
  let out = null;
  let direct = null;
  let offset = 0;
  let chunks = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    if (!value || typeof value.length !== 'number') throw new Error('冻结帧数据不完整');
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
// 读一张 RGBA 原始像素帧，校验字节数后整张画进桌面画布（canvas 由 CSS 铺满窗口，
// 半分辨率预览会被等比放大显示）。
async function drawRgbaFrame(url, pixelW, pixelH, timing, timeNow) {
  const fetchAt = timeNow();
  const response = await fetch(url, { cache: 'no-store' });
  if (!response || !response.ok) throw new Error('冻结帧读取失败');
  timing.fetchMs = Math.round(timeNow() - fetchAt);
  const expectedBytes = frameByteLength(pixelW, pixelH);
  if (expectedBytes < 0) throw new Error('冻结帧数据不完整');
  const bufferAt = timeNow();
  const buffer = await readFrameBody(response, timing, bufferAt, timeNow, expectedBytes);
  timing.bufferMs = Math.round(timeNow() - bufferAt);
  if (!desktopCanvas || buffer.byteLength !== expectedBytes) {
    throw new Error('冻结帧数据不完整');
  }
  desktopCanvas.width = pixelW; desktopCanvas.height = pixelH;
  const pixelsCtx = desktopCanvas.getContext('2d');
  if (!pixelsCtx) throw new Error('画布不可用');
  const putAt = timeNow();
  pixelsCtx.putImageData(new ImageData(new Uint8ClampedArray(buffer), pixelW, pixelH), 0, 0);
  timing.putMs = Math.round(timeNow() - putAt);
  desktopCanvas.hidden = false;
  image.hidden = true;
  pixelsCanvas = desktopCanvas;
}
// 预览帧先亮窗，高清整帧到达后整张换上去；失败或会话已关就保留预览，不影响框选。
async function upgradeSharpFrame(url, pixelW, pixelH, timeNow) {
  const startedAt = timeNow();
  const timing = {};
  try {
    await drawRgbaFrame(url, pixelW, pixelH, timing, timeNow);
    timing.totalMs = Math.round(timeNow() - startedAt);
    diagnostic('selection-sharp', timing);
  } catch { /* 保留预览帧 */ }
}
(async () => {
  let errorCode = 'selection-init';
  // 初始化各步耗时：只用 performance.now() 差值（整数毫秒），就绪后一次性上报。
  const timeNow = () => (typeof performance !== 'undefined' && typeof performance?.now === 'function') ? performance.now() : 0;
  const t0 = timeNow();
  const timing = {};
  try {
    const payload = await window.selection.init();
    timing.initMs = Math.round(timeNow() - t0);
    errorCode = 'image-decode';
    const pixelW = payload.windowFrame ? payload.windowFrame.width : 0, pixelH = payload.windowFrame ? payload.windowFrame.height : 0;
    if (payload.pixelsUrl) {
      // 冻结帧走进程内资源协议直传原始 RGBA，不编码 PNG、不过 base64，直接画入 canvas。
      // 整帧够大时先取半分辨率预览把选区窗尽快亮出来，高清整帧到了再换上去。
      const previewW = payload.previewUrl ? Math.floor(pixelW / 2) : 0;
      const previewH = payload.previewUrl ? Math.floor(pixelH / 2) : 0;
      if (previewW > 0 && previewH > 0) {
        await drawRgbaFrame(payload.previewUrl, previewW, previewH, timing, timeNow);
      } else {
        await drawRgbaFrame(payload.pixelsUrl, pixelW, pixelH, timing, timeNow);
      }
    } else if (payload.bmpBytes) {
      // 直接收原图字节做 Blob，省掉一长串 base64 data URL 的解析；解码完立刻回收。
      const blobUrl = URL.createObjectURL(new Blob([payload.bmpBytes], { type: 'image/bmp' }));
      image.src = blobUrl;
      try { await image.decode(); } finally { URL.revokeObjectURL(blobUrl); }
    } else {
      image.src = payload.dataUrl;
      await image.decode();
    }
    windowFrame = payload.windowFrame;
    roundedDefault = payload.roundedDefault === true;
    rounded = roundedDefault;
    syncRounded();
    windowRegions = Array.isArray(payload.windowRegions) ? payload.windowRegions : [];
    if (windowRegions.length) { initialHint = '点击选窗口 · 拖动框选 · Shift 手动 · Esc 退出'; hint.textContent = initialHint; }
    errorCode = 'selection-ready';
    if (payload.mode === 'desktop') {
      // 跨屏：屏幕矩形只用于把控件留在真实屏上，框选坐标仍是本页局部坐标。
      desktopFrame = payload.frame;
      // 原始物理矩形另存一份；控件布局用 CSS 投影，长图判定绝不从投影反推。
      desktopPhysicalScreens = payload.screens.map(({ x, y, width, height }) => ({ x, y, width, height }));
      desktopMode = true;
      remapDesktopScreens();
      initialHint = windowRegions.length ? '点击选窗口 · 拖动框选 · Shift 手动 · Esc 退出' : '拖动框选，可跨屏；选区内滚动接长图 · Esc 退出';
      hint.textContent = initialHint;
      document.body.classList.add('desktop-mode');
      syncLongCaptureState();
    }
    const readyAt = timeNow();
    await window.selection.ready();
    ready = true;
    timing.readyMs = Math.round(timeNow() - readyAt);
    timing.totalMs = Math.round(timeNow() - t0);
    diagnostic('selection-timing', timing);
    // 预览帧已经上屏后再去取高清整帧，不跟亮窗那两帧抢渲染。
    if (payload.pixelsUrl && payload.previewUrl && pixelW > 0 && pixelH > 0) {
      upgradeSharpFrame(payload.pixelsUrl, pixelW, pixelH, timeNow);
    }
    if (typeof globalThis.detectPanelRegions === 'function' || typeof Worker === 'function') setTimeout(() => {
      try { findVisualCandidates(); } catch { /* visual fallback is optional */ }
    }, 0);
    // The bounded native MSAA query may still be pending. Pull only after ready and queue the
    // result: the table is adopted by the next eligible pointer move, never by a late repaint.
    try {
      Promise.resolve(window.selection.windowRegionsDetailed?.()).then(patches => {
        if (ready && Array.isArray(patches) && patches.length) pendingWindowRegionDetail = patches;
      }).catch(() => {});
    } catch { /* optional detail failure keeps the fast fallback and is deliberately silent */ }
    // 基准窗口候选还在后台查时选区窗已经先亮了：到齐后整表拉回，下一次合格移动采用。
    if (payload.windowRegionsPending === true) {
      try {
        Promise.resolve(window.selection.windowRegionsBase?.()).then(rows => {
          if (ready && Array.isArray(rows) && rows.length) pendingWindowRegionsBase = rows;
        }).catch(() => {});
      } catch { /* optional late base keeps manual drag */ }
    }
    updateActions();
    if (desktopMode) {
      // ready 之后窗口才定到 union 尺寸，视口比例可能变，重投影并重算长图入口。
      remapDesktopScreens();
      syncLongCaptureState();
      placeDesktopChrome();
    }
  } catch (error) {
    diagnostic('renderer-error', { errorName: error.name, errorCode });
    await window.selection.cancel('failed');
  }
})();
document.addEventListener('pointerdown', event => {
  if (reboxConfirmOpen) return;
  // 另存菜单开着时点菜单外：只收菜单，不穿透成新框选，也不误触被菜单盖住的控件。
  if (saveMenuOpen && !saveMenuInside(event.target)) {
    closeSaveMenu(false);
    if (!toolbar.contains(event.target)) return;
  }
  if (!ready || committing || exitPending || editLocked() || event.button !== 0 || toolbar.contains(event.target) || !viewer.hidden) return;
  if (favoriteMenuOpen) closeFavoriteMenu();
  if (longToken || editorDocument) {
    const p = point(event);
    if (p.x >= rect.x && p.x <= rect.x + rect.width && p.y >= rect.y && p.y <= rect.y + rect.height) openViewer();
    return;
  }
  if (origin) return;
  // 重新拖框就换成图了：上一张的收藏状态和菜单作废。
  resetFavorite();
  origin = point(event);
  candidateDown = candidateAt(origin, event.shiftKey);
  hoverCandidate = undefined;
  dragMode = hitTest(origin);
  dragRect = rect ? { ...rect } : undefined;
  if (dragMode === 'new') { rounded = roundedDefault; syncRounded(); }
  longToken = undefined;
  longPreview.hidden = true;
  hideDecorations();
  document.body.style.cursor = cursors[dragMode];
  pointerId = event.pointerId;
  document.body.setPointerCapture(pointerId);
  toolbar.hidden = true;
  box.hidden = false;
  document.body.classList.toggle('window-hover', Boolean(candidateDown));
  // 候选待定态保留蒙版（配内侧描边）；转手动或固定后才回到旧的「隐藏蒙版 + 外阴影」。
  if (candidateDown) { paintSelection(candidateDown); veil.hidden = false; }
  else { veil.hidden = true; update(event); }
});
document.addEventListener('pointermove', event => {
  if (reboxConfirmOpen) return;
  if (!ready || committing || exitPending || editLocked() || !viewer.hidden) return;
  if (origin) {
    if (event.pointerId !== pointerId) return;
    if (candidateDown && Math.hypot(event.clientX-origin.x,event.clientY-origin.y) > 3) candidateDown = undefined;
    if (!candidateDown) {
      document.body.classList.remove('window-hover');
      veil.hidden = true;
      update(event);
    }
  } else {
    // Adopt a queued detail result here and only here: no fixed rectangle, no manual Shift, no
    // editor document and no viewer, so this move can show the new table without contradicting
    // a selection the user already made from the visible fallback.
    if (pendingWindowRegionsBase && !rect && !event.shiftKey && !longToken && !editorDocument) {
      const before = initialHint;
      windowRegions = pendingWindowRegionsBase; pendingWindowRegionsBase = undefined;
      if (windowRegions.length) {
        initialHint = '点击选窗口 · 拖动框选 · Shift 手动 · Esc 退出';
        if (hint.textContent === before) hint.textContent = initialHint;
      }
      try { findVisualCandidates(); } catch { /* visual fallback is optional */ }
    }
    if (pendingVisualPanels && !rect && !event.shiftKey && !longToken && !editorDocument) {
      visualPanels = pendingVisualPanels; pendingVisualPanels = undefined;
    }
    if (pendingVisualControls && !rect && !event.shiftKey && !longToken && !editorDocument) {
      visualControls = pendingVisualControls; pendingVisualControls = undefined;
    }
    if (pendingWindowRegionDetail && !rect && !event.shiftKey && !longToken && !editorDocument) {
      const patch = pendingWindowRegionDetail;
      pendingWindowRegionDetail = undefined;
      applyWindowRegionDetailPatch(patch);
    }
    hoverAt(event);
    document.body.style.cursor = longToken || editorDocument ? 'default' : cursors[hitTest(point(event))];
  }
});
document.addEventListener('pointerup', event => {
  if (reboxConfirmOpen) return;
  if (!origin || committing || event.button !== 0 || event.pointerId !== pointerId) return;
  if (candidateDown && Math.hypot(event.clientX-origin.x,event.clientY-origin.y) <= 3) {
    rect = { ...candidateDown }; paintSelection(rect); syncLongCaptureState();
  } else update(event);
  // 固定后沿用旧路径：蒙版隐藏、框用外阴影，和手动框选完全一致。
  veil.hidden = true;
  clearCandidates();
  diagnostic('selection-input', { width: rect.width, height: rect.height, mode: dragMode });
  origin = undefined;
  dragMode = undefined;
  dragRect = undefined;
  releasePointer();
  document.body.style.cursor = cursors[hitTest(point(event))];
  if (rect.width < 2 || rect.height < 2) {
    clearSelection('tiny-selection');
    hint.textContent = '选区太小，重新拖动框选 · 右键 / Esc 退出';
    return;
  }
  // 松手只固定选区；只有显式点击或回车才触发文件／剪贴板写入。
  hint.textContent = crossScreenSelection()
    ? `${dimensions()} · ${CROSS_SCROLL_MESSAGE} · 回车复制 · Esc 退出`
    : `${dimensions()} · 回车复制并退出 · Esc 退出`;
  placeToolbar();
});
function cancelSelectionGesture(event) {
  if (reboxConfirmOpen) return;
  if (event && pointerId !== undefined && event.pointerId !== pointerId) return;
  if (origin && !committing) clearSelection('pointer-cancel');
  else clearCandidates();
}
document.addEventListener('pointercancel', cancelSelectionGesture);
document.addEventListener('lostpointercapture', event => { if (pointerId !== undefined) cancelSelectionGesture(event); });
window.addEventListener?.('blur', () => { stopViewerDrag(); cancelSelectionGesture(); });
// 录制取消后主进程会把选区页重新亮出来并调 window.selectionRecordingEnded：恢复工具条，让用户能重选或再录一次。
// 不用 window focus：准备阶段点一下选区窗也会触发 focus，会把正在等的录制状态误重置。
window.selectionRecordingEnded = () => {
  if (!recording) return;
  recording = false;
  videoPreparing = false;
  committing = false;
  toolbar.hidden = false;
  lockOutput(false);
  updateActions();
  hint.textContent = '已退出录制，可以重新选择或再录一次';
};
// 键盘菜单键（Shift+F10 / 菜单键）触发的 contextmenu 不是鼠标右键：不劫持原生菜单，也不清框。
function keyboardMenuEvent(event) { return event.button !== 2 && event.detail === 0; }
// 收藏主按钮含星形 svg/path 和文字：按包含关系判定，点在按钮哪一块都算主按钮本身。
function favoriteButtonHit(target) {
  if (!target || !favoriteBtn) return false;
  if (target === favoriteBtn) return true;
  return typeof favoriteBtn.contains === 'function' && favoriteBtn.contains(target);
}
// 右键收藏主按钮：确保收藏成功再退出、不复制不保存。
// 已收藏不取消也不重复写；取消后有历史 id 用 favoriteSet true；失败/无效/未确认成功一律留框。
// 长图/编辑稿仍走 requestExit 带确认的退出保护；等待中不抢退，换选区后旧回包不再生效。
async function favoriteThenExit() {
  if (!canFavorite() || favoriteBusy) return;
  const epoch = favoriteEpoch;
  if (!favoriteState.favorite) {
    const ok = await toggleFavorite({ ensure: true });
    if (!ok || epoch !== favoriteEpoch) return;
  }
  if (!rect || favoriteBusy || !favoriteState.favorite) return;
  exitAfterFavorite(epoch);
}
function exitAfterFavorite(epoch) {
  if (epoch !== favoriteEpoch || !rect || favoriteBusy || !favoriteState.favorite) return;
  if (longToken || editorDocument) {
    diagnostic('selection-dismiss', { dismissSource: 'context-menu', hasLongImage: true, accepted: false });
    requestExit('context-menu');
    return;
  }
  diagnostic('selection-dismiss', { dismissSource: 'context-menu', hasLongImage: false, accepted: true });
  window.selection.cancel('context-menu');
}
async function favoriteGroupThenExit(groupId) {
  if (!canFavorite() || favoriteBusy) return;
  const epoch = favoriteEpoch;
  favoriteBusy = true;
  syncFavoriteUI();
  try {
    if (!favoriteState.id) {
      const captured = await window.selection.favoriteCapture({ ...rect }, longToken || '', rounded && !longToken);
      if (epoch !== favoriteEpoch) return;
      if (!applyFavoriteState(captured)) throw new Error('收藏没有成功');
    }
    const ids = favoriteState.groups.map(group => group.id);
    if (!favoriteState.favorite || !ids.includes(groupId)) {
      const next = await window.selection.favoriteSetGroups(favoriteState.id, [...ids, ...(ids.includes(groupId) ? [] : [groupId])]);
      if (epoch !== favoriteEpoch) return;
      if (!applyFavoriteState(next)) throw new Error('分组没改成功');
    }
    if (!favoriteState.favorite || !favoriteState.groups.some(group => group.id === groupId)) throw new Error('分组没改成功');
    syncFavoriteUI();
    if (favoriteMenuOpen) renderFavoriteMenu();
    hint.textContent = `已收藏到「${favoriteGroups.find(group => group.id === groupId)?.name || '分组'}」· 正在退出截图`;
    await new Promise(resolve => setTimeout(resolve, 320));
    if (epoch !== favoriteEpoch) return;
    closeFavoriteMenu();
    favoriteBusy = false;
    syncFavoriteUI();
    exitAfterFavorite(epoch);
  } catch (error) {
    if (epoch !== favoriteEpoch) return;
    hint.textContent = `分组收藏没成：${favoriteMessage(error)} · 可重试`;
  } finally {
    if (epoch === favoriteEpoch) {
      favoriteBusy = false;
      syncFavoriteUI();
      if (favoriteMenuOpen) renderFavoriteMenu();
    }
  }
}
document.addEventListener('contextmenu', event => {
  if (keyboardMenuEvent(event)) return;
  event.preventDefault();
  if (reboxConfirmOpen) return;
  if (!ready || committing || exitPending || editLocked() || !viewer.hidden) return;
  // 分组菜单开着时右键先只收菜单，不清框也不退出。
  if (favoriteMenuOpen) { closeFavoriteMenu(); return; }
  // 另存菜单开着时右键同样只收菜单，不清框、不退出、不误触。
  if (saveMenuOpen) { closeSaveMenu(false); return; }
  // 编辑稿：右键仍申请一次带确认的退出，不丢草稿也不重新框选。
  if (editorDocument) {
    if (longToken && favoriteButtonHit(event.target)) {
      if (!favoriteBusy) favoriteThenExit();
      return;
    }
    diagnostic('selection-dismiss', { dismissSource: 'context-menu', hasLongImage: true, accepted: false }); requestExit('context-menu'); return;
  }
  // 未编辑长图：右键预览或空白＝同轮重新框选，不再直接退出。
  // 星形主按钮仍先确保收藏再退出；工具栏其它按钮不误触。
  if (longToken) {
    if (favoriteButtonHit(event.target)) {
      if (!favoriteBusy) favoriteThenExit();
      return;
    }
    if (toolbar.contains(event.target) || favoriteInside(event.target)) return;
    if (favoriteBusy) return;
    if (favoriteState.favorite) { clearSelection('context-menu'); return; }
    openReboxConfirm();
    return;
  }
  // 工具栏里只有收藏主按钮接右键收藏退出；其余按钮、分组箭头与分组弹层不误触也不清框。
  if (favoriteButtonHit(event.target)) {
    if (!favoriteBusy) favoriteThenExit();
    return;
  }
  if (toolbar.contains(event.target) || favoriteInside(event.target)) return;
  // 收藏异步进行中右键不抢退也不清框，等回包再说。
  if (favoriteBusy) return;
  // 普通选区：已收藏的右键空白处直接退出并保留收藏；未收藏仍是原逻辑（先清框，再右键退出）。
  if (favoriteState.favorite) {
    diagnostic('selection-dismiss', { dismissSource: 'context-menu', hasLongImage: false, accepted: true });
    window.selection.cancel('context-menu');
    return;
  }
  if (origin || rect) clearSelection('context-menu');
  else window.selection.cancel('context-menu');
});
document.addEventListener('keyup', event => {
  if (reboxConfirmOpen) return;
  if (event.key === 'Shift' && ready && !committing && !exitPending && !origin && !rect) hint.textContent = initialHint;
});
document.addEventListener('keydown', event => {
  if (reboxConfirmOpen) {
    event.preventDefault?.();
    if (event.repeat) return;
    if (event.key === 'Escape') { closeReboxConfirm(true); return; }
    if (event.key === 'Tab') { setReboxFocus(reboxFocus === 'keep' ? 'discard' : 'keep'); return; }
    if (event.key === 'Enter' || event.key === ' ') {
      if (reboxFocus === 'discard') discardRebox(); else closeReboxConfirm(true);
    }
    return;
  }
  if (favoriteMenuOpen && event.key === 'Escape' && !event.repeat) {
    event.preventDefault();
    closeFavoriteMenu();
    return;
  }
  // 另存菜单：Esc 只收菜单并还焦点给箭头；方向键/Home/End 在菜单项间移动；Tab 收起后照常走焦点。
  if (saveMenuOpen && event.key === 'Escape' && !event.repeat) {
    event.preventDefault?.();
    closeSaveMenu(true);
    return;
  }
  if (saveMenuOpen && saveMenuInside(event.target)) {
    const items = saveMenuItems();
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault?.();
      if (items.length) {
        const at = items.indexOf(document.activeElement);
        const next = event.key === 'ArrowDown' ? (at + 1) % items.length : (at <= 0 ? items.length - 1 : at - 1);
        items[next].focus();
      }
      return;
    }
    if (event.key === 'Home' || event.key === 'End') {
      event.preventDefault?.();
      if (items.length) items[event.key === 'Home' ? 0 : items.length - 1].focus();
      return;
    }
    if (event.key === 'Tab') { closeSaveMenu(true); return; }
  }
  // 焦点在箭头或菜单项上时回车归它们自己：箭头开合菜单、菜单项原生激活。
  if (event.key === 'Enter' && saveMenuInside(event.target)) return;
  // 箭头上的上下键：开菜单并落到第一项，已打开则先聚焦项。
  if (event.target === saveMore && (event.key === 'ArrowDown' || event.key === 'ArrowUp') && !event.repeat) {
    event.preventDefault?.();
    if (saveMenuOpen) saveMenuItems()[0]?.focus?.(); else openSaveMenu(true);
    return;
  }
  if (event.key === 'Shift' && ready && !committing && !exitPending && !editLocked() && !rect) {
    if (origin) {
      // 候选待定态里按 Shift：立刻转手动，回到旧的遮罩路径，框回到按下点由下一次移动重画。
      candidateDown = undefined;
      document.body.classList.remove('window-hover');
      veil.hidden = true;
      paintSelection({x: origin.x, y: origin.y, width: 0, height: 0});
    } else clearCandidates();
    hint.textContent = 'Shift 手动框选';
  }
  // 退出确认期间不接任何快捷键：结果回来前不能重框、重开、提交或二次申请。
  if (exitPending) { if (['Escape', 'Enter', ' '].includes(event.key)) event.preventDefault(); return; }
  // 视频准备阶段工具条已收起、本页鼠标都不接：Esc 等同浮条的「取消」，
  // 让主进程收掉这一轮录制并调 selectionRecordingEnded 把工具条放回来。
  if (videoPreparing && event.key === 'Escape') {
    event.preventDefault();
    if (event.repeat) return;
    const cancelVideo = window.selection?.cancelVideo;
    if (typeof cancelVideo !== 'function') return;
    Promise.resolve(cancelVideo()).catch(() => {});
    return;
  }
  if (['ArrowUp', 'ArrowDown'].includes(event.key)) {
    if (event.defaultPrevented || event.ctrlKey || event.altKey || event.metaKey || event.shiftKey ||
        !ready || committing || origin || !rect || longToken || editorDocument || !viewer.hidden || editLocked() ||
        toolbar.contains(event.target)) return;
    event.preventDefault();
    if (crossScreenSelection()) { hint.textContent = CROSS_SCROLL_MESSAGE; return; }
    return startScrolling({ x: rect.x + rect.width / 2, y: rect.y + rect.height / 2 });
  }
  if (editLocked()) { if (['Escape', 'Enter'].includes(event.key)) event.preventDefault(); return; }
  if (editorDocument && event.key === 'Escape') {
    event.preventDefault(); if (!event.repeat && !committing) requestExit('escape-key'); return;
  }
  // 普通框选（还没有成图、没有编辑稿）按 Esc 整轮退出：旧 Electron 版由主进程的
  // before-input-event 接这根线，Go 版没有，补在页面里；重复键与处理中不重复发。
  if (event.key === 'Escape' && !longToken && !editorDocument) {
    event.preventDefault();
    if (event.repeat || committing || recording) return;
    window.selection.cancel('escape-key');
    return;
  }
  if (event.target === editButton) return;
  if (!viewer.hidden && event.key === 'Tab') {
    const controls = [zoomOut, zoomIn, zoomFit, zoomOriginal, document.querySelector('#viewer-close'), viewport, retake, editButton, save, copy]
      .filter(node => node && !node.hidden && !node.disabled);
    const at = controls.indexOf(event.target);
    if (at < 0 || (!event.shiftKey && at === controls.length - 1) || (event.shiftKey && at === 0)) {
      event.preventDefault(); controls[event.shiftKey ? controls.length - 1 : 0].focus();
    }
    return;
  }
  if (longToken && event.key === 'Escape') {
    event.preventDefault();
    if (event.repeat || committing) return;
    if (!viewer.hidden) closeViewer(); else requestExit('escape-key');
    return;
  }
  if ((longToken || editorDocument) && event.target === longPreview && ['Enter', ' '].includes(event.key)) {
    event.preventDefault(); if (!event.repeat) openViewer(); return;
  }
  if (event.key !== 'Enter' || event.repeat || viewer.contains(event.target) || event.target === retake) return;
  // 焦点在保存按钮、它的箭头或另存菜单项时，保留原生回车激活对应按钮；其余位置默认复制。
  if (event.target === save || event.target === saveAs || saveMenuInside(event.target)) return;
  // 收藏按钮、分组菜单和新建分组输入框里的回车只归它们自己。
  if (favoriteInside(event.target)) return;
  // 焦点在「圆角」开关上：普通回车只切换，修饰键不做副作用。
  if (event.target === copyRounded) {
    event.preventDefault();
    if (!copyRounded.disabled && !event.ctrlKey && !event.metaKey && !event.altKey && !event.shiftKey) toggleRounded();
    return;
  }
  // 带修饰键的回车不是“确认复制”：Ctrl/⌘+Enter 是聊天里发消息的手势，Shift+Enter 是换行，
  // Alt+Enter 也常被别的程序占用。这里连复制按钮自己的默认激活也一起挡掉。
  if (event.ctrlKey || event.metaKey || event.altKey || event.shiftKey) { event.preventDefault(); return; }
  event.preventDefault();
  commit('copy');
});
save.addEventListener('click', () => commit('save-quick'));
saveAs.addEventListener('click', () => { closeSaveMenu(false); return commit('save'); });
copy.addEventListener('click', () => commit('copy'));
copyRounded.addEventListener('click', toggleRounded);
recordGif.addEventListener('click', startRecording);
recordVideo?.addEventListener('click', startVideoRecording);

document.addEventListener('wheel', async event => {
  if (exitPending || editLocked() || reboxConfirmOpen) return;
  if (editorDocument && viewer.hidden) { event.preventDefault(); hint.textContent = '成图与编辑已保留 · 点击「编辑」查看或继续标注；重来请点「重新框选」'; return; }
  if (!viewer.hidden) {
    stopViewerDrag();
    if (event.ctrlKey || event.metaKey) { event.preventDefault(); setZoom(zoom * (event.deltaY < 0 ? 1.15 : 1 / 1.15)); }
    return;
  }
  const p = point(event);
  const inside = Boolean(rect && p.x >= rect.x && p.x <= rect.x + rect.width && p.y >= rect.y && p.y <= rect.y + rect.height);
  diagnostic('wheel', { ready, drawing: Boolean(origin), committing, inside, hasRect: Boolean(rect), hasLongImage: Boolean(longToken),
    accepted: Boolean(ready && !committing && !origin && rect && event.deltaY !== 0 && inside && !toolbar.contains(event.target) && !longToken) });
  if (!ready || committing || origin || !rect || !event.deltaY || toolbar.contains(event.target)) return;
  if (p.x < rect.x || p.x > rect.x + rect.width || p.y < rect.y || p.y > rect.y + rect.height) return;
  event.preventDefault();
  // 先看成图：视口比例变化可能让原框重算成跨屏，不能把完成图或未完整警告盖成跨屏提示。
  if (longToken) { hint.textContent = `${longWarning ? `仅保留已接部分：${longWarning} · ` : ''}点击放大 · 右键重框 · 保存或复制成功后退出`; return; }
  // 选框跨了屏或落进屏间空洞：合成图不是可滚动窗口，滚轮不接长图；静态保存/复制照常。
  if (crossScreenSelection()) { hint.textContent = CROSS_SCROLL_MESSAGE; return; }
  return startScrolling(p);
}, { passive: false });
async function startRecording(event) {
  clearCandidates();
  // 有编辑稿时不能悄悄丢掉转去录制：先把选择交回给用户。
  if (editorDocument) {
    hint.textContent = '编辑内容尚未保存，不能直接转 GIF 录制：请先保存或复制，或点「重新框选」';
    return;
  }
  // 与长截图同一套前置门：成图/编辑中/忙/拖动中都不接，防双击。
  if (!ready || committing || recording || origin || !rect || rect.width < 2 || rect.height < 2 ||
      longToken || !viewer.hidden || editLocked()) return;
  if (crossScreenSelection()) { hint.textContent = RECORD_CROSS_MESSAGE; return; }
  recording = true;
  committing = true;
  document.body.style.cursor = 'default';
  lockOutput(true);
  updateActions();
  hint.textContent = '正在开启 GIF 录制…';
  try {
    // 只交选区与圆角意图：主进程隐藏本窗、开独立录制浮条，本页不操纵录制窗口。
    const result = await window.selection.beginRecord({ x: rect.x, y: rect.y, width: rect.width, height: rect.height }, rounded);
    // 两段式：主进程先建窗、亮出录制浮条，等用户在浮条上点「开始」才真正采屏。
    if (result?.ready !== true && result?.started !== true) throw new Error('录制没有开始，请重试');
    // 进入录制准备：把本页的工具条和提示收掉，屏上只留选区框与录制浮条。
    toolbar.hidden = true;
    hint.textContent = 'GIF 录制已就绪 · 在浮条上点「开始」才开录';
  } catch (error) {
    recording = false;
    committing = false;
    document.body.style.cursor = event ? cursors[hitTest(point(event))] : 'default';
    lockOutput(false);
    updateActions();
    hint.textContent = `GIF 录制未开始：${error.message}`;
  }
}
async function startVideoRecording(event) {
  clearCandidates();
  // 与 GIF 录制同一套前置门：有编辑稿、成图中、拖动中都不接，防双击。
  if (editorDocument) {
    hint.textContent = '编辑内容尚未保存，不能直接转视频录制：请先保存或复制，或点「重新框选」';
    return;
  }
  if (!ready || committing || recording || origin || !rect || rect.width < 2 || rect.height < 2 ||
      longToken || !viewer.hidden || editLocked()) return;
  // 视频录制只支持单屏内的选区：跨屏不合成一块画面。
  if (crossScreenSelection()) { hint.textContent = '视频录制只支持单屏内的选区'; return; }
  recording = true;
  committing = true;
  document.body.style.cursor = 'default';
  lockOutput(true);
  updateActions();
  hint.textContent = '正在开启视频录制…';
  try {
    const result = await window.selection.beginVideo({
      rect: { x: rect.x, y: rect.y, width: rect.width, height: rect.height },
    });
    if (result?.started !== true) throw new Error('录制没有开始，请重试');
    // 进入录制准备：收起本页工具条，屏上保留选区框与蒙版，等用户在浮条上点「开始」。
    videoPreparing = true;
    toolbar.hidden = true;
    hint.textContent = '视频录制已准备 · 请在指示条选择声音并开始';
  } catch (error) {
    recording = false;
    committing = false;
    document.body.style.cursor = event ? cursors[hitTest(point(event))] : 'default';
    lockOutput(false);
    updateActions();
    const message = String(error?.message || '请重试').replace(/^Error invoking remote method '[^']+':\s*(?:Error:\s*)?/, '');
    hint.textContent = `视频录制未开始：${message}`;
  }
}
async function startScrolling(p) {
  clearCandidates();
  // 旧资格门先退：已成图/编辑中/采集中都不改提示、不重开。
  if (!ready || committing || origin || !rect || longToken || editorDocument || !viewer.hidden || editLocked()) return;
  if (crossScreenSelection()) { hint.textContent = CROSS_SCROLL_MESSAGE; return; }
  const epoch = ++scrollEpoch;
  document.body.style.cursor = 'default';
  committing = true;
  lockOutput(true);
  updateActions();
  hint.textContent = '正在开启长截图，等选区界面收起后，鼠标放正文内用滚轮或 ↑↓ 滚动；用浮条或托盘完成。';
  try {
    const result = await window.selection.beginScroll({ ...rect });
    if(result?.canceled&&epoch===scrollEpoch){
      committing=false;document.body.style.cursor=cursors[hitTest(p)];lockOutput(false);updateActions();
      hint.textContent='已返回框选 · 可再试长截图';return;
    }
    if (!result?.started && epoch === scrollEpoch) throw new Error('长截图没有开始，请重试');
  } catch (error) {
    if (epoch !== scrollEpoch) return;
    committing = false;
    document.body.style.cursor = cursors[hitTest(p)];
    lockOutput(false);
    updateActions();
    diagnostic('worker-error', { errorName: error.name, errorMessage: error.message });
    hint.textContent = `长截图未开始：${error.message}`;
  }
}
// 屏幕重置或视口变化后，物理↔CSS 比例与控件位置都要重算。
window.addEventListener?.('resize', () => {
  cancelSelectionGesture();
  if (saveMenuOpen) placeSaveMenu();
  if (!desktopMode) return;
  remapDesktopScreens();
  syncLongCaptureState();
  if (rect && !toolbar.hidden) placeToolbar(); else placeDesktopChrome();
  if (reboxConfirmOpen) placeReboxConfirm();
});
window.selection.onScrollComplete(async result => {
  const epoch = ++scrollEpoch;
  if (!result.ok) {
    committing = false;
    lockOutput(false);
    updateActions();
    hint.textContent = result.message;
    return;
  }
  committing = true;
  lockOutput(true);
  updateActions();
  let errorCode = 'preview-layout';
  try {
    if (!rect) throw new Error('预览选区已失效');
    longToken = result.token;
    resetFavorite();
    longWarning = result.warning || '';
    const report = window.__longDeco && window.__longDeco.width === result.width && window.__longDeco.height === result.height ? window.__longDeco : null;
    longDecorations = report && Array.isArray(report.decorations) ? report.decorations : [];
    longDecoSize = longDecorations.length ? { width: result.width, height: result.height } : null;
    longPreview.src = result.preview;
    longPreview.style.left = `${rect.x}px`;
    longPreview.style.top = `${rect.y}px`;
    longPreview.style.width = `${rect.width}px`;
    longPreview.style.height = `${rect.height}px`;
    longPreview.hidden = false;
    // 框选阴影随选框一起隐藏，缩略图阶段改由底层暗幕隔开背景；成图仍绘制在暗幕上方。
    veil.hidden = false;
    box.hidden = true;
    document.body.style.cursor = 'default';
    hint.textContent = '正在打开长图预览…尚未保存';
    placeToolbar();
    errorCode = 'preview-decode';
    let thumbnailFailed = false;
    try { await longPreview.decode(); }
    catch (error) {
      if (epoch !== scrollEpoch) return;
      thumbnailFailed = true;
      longPreview.alt = '缩略图未能显示，点击查看原图';
      diagnostic('renderer-error', { errorName: error.name, errorCode });
    }
    if (epoch !== scrollEpoch) return;
    errorCode = 'preview-layout';
    await new Promise(resolve => window.requestAnimationFrame(() => window.requestAnimationFrame(resolve)));
    if (epoch !== scrollEpoch) return;
    if (!await window.selection.previewReady(result.token)) throw new Error('预览事务已失效');
    if (epoch !== scrollEpoch) return;
    committing = false;
    lockOutput(false);
    retake.hidden = true;
    updateActions();
    hint.textContent = `${result.width} × ${result.height} 像素 · ${result.warning ? `仅保留已接部分：${result.warning} · ` : ''}点击放大 · 右键重框${thumbnailFailed ? ' · 缩略图未能显示，仍可保存或复制' : ''} · 尚未保存`;
    drawDecorations();
  } catch (error) {
    if (epoch !== scrollEpoch) return;
    diagnostic('renderer-error', { errorName: error.name, errorCode });
    await window.selection.cancel('failed').catch(() => {});
  }
});

