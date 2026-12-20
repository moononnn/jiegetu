'use strict';
const closeBtn = document.querySelector('#close');
const stageEl = document.querySelector('#stage');
const imageEl = document.querySelector('#image');
const hintEl = document.querySelector('#hint');
const metaEl = document.querySelector('#meta');
const zoomOutBtn = document.querySelector('#zoomOut');
const zoomResetBtn = document.querySelector('#zoomReset');
const zoomInBtn = document.querySelector('#zoomIn');

const ZOOM_MIN = 0.3, ZOOM_MAX = 8, ZOOM_STEP = 1.18;
const view = { scale: 1, x: 0, y: 0, dragging: false, moved: false, lastDragAt: 0, startX: 0, startY: 0, originX: 0, originY: 0 };
let openSeq = 0;
let closing = false;

// 图比舞台大才允许拖；拖出去的部分不能把边缘拖进舞台里面，没放大时自动居中。
function clampView() {
  const rect = stageEl.getBoundingClientRect();
  const baseW = (imageEl.offsetWidth || 0) * view.scale;
  const baseH = (imageEl.offsetHeight || 0) * view.scale;
  if (!baseW || !baseH || !rect.width || !rect.height) { view.x = 0; view.y = 0; return false; }
  const maxX = Math.max(0, (baseW - rect.width) / 2);
  const maxY = Math.max(0, (baseH - rect.height) / 2);
  view.x = Math.min(maxX, Math.max(-maxX, view.x));
  view.y = Math.min(maxY, Math.max(-maxY, view.y));
  return maxX > 0 || maxY > 0;
}

function applyView() {
  const pannable = clampView();
  imageEl.style.transform = `translate(${view.x}px, ${view.y}px) scale(${view.scale})`;
  const percent = Math.round(view.scale * 100);
  zoomResetBtn.textContent = view.scale === 1 ? '适应' : `${percent}%`;
  stageEl.classList.toggle('zoomed', view.scale > 1.02);
  stageEl.classList.toggle('pannable', pannable);
}

function resetView() {
  view.scale = 1; view.x = 0; view.y = 0; view.dragging = false; view.moved = false; view.lastDragAt = 0;
  stageEl.classList.remove('dragging');
  applyView();
}

// 以指针为不动点缩放：放大时指着哪里，哪里就留在原地。
function zoomAt(nextScale, offsetX, offsetY) {
  const scale = Math.min(ZOOM_MAX, Math.max(ZOOM_MIN, nextScale));
  if (scale === view.scale) return;
  const ratio = scale / view.scale;
  view.x = offsetX - (offsetX - view.x) * ratio;
  view.y = offsetY - (offsetY - view.y) * ratio;
  view.scale = scale;
  applyView();
}

function centerOffset() {
  const rect = stageEl.getBoundingClientRect();
  return { x: rect.width / 2, y: rect.height / 2, rect };
}

function requestClose() {
  if (closing) return;
  closing = true;
  Promise.resolve(window.stashPreview.close()).catch(() => { closing = false; });
}

function showPayload(payload) {
  const seq = ++openSeq;
  closing = false;
  const dataUrl = typeof payload?.dataUrl === 'string' ? payload.dataUrl : '';
  const width = Number(payload?.width) || 0;
  const height = Number(payload?.height) || 0;
  metaEl.textContent = width && height ? `${width} × ${height}` : '';
  resetView();
  if (!dataUrl) {
    imageEl.classList.add('loading');
    imageEl.removeAttribute('src');
    hintEl.textContent = '这张图读不出来';
    hintEl.hidden = false;
    return;
  }
  imageEl.classList.add('loading');
  hintEl.textContent = '正在打开大图…';
  hintEl.hidden = false;
  imageEl.onload = () => {
    if (seq !== openSeq) return;
    imageEl.classList.remove('loading');
    hintEl.hidden = true;
    applyView();
  };
  imageEl.onerror = () => {
    if (seq !== openSeq) return;
    imageEl.classList.remove('loading');
    hintEl.textContent = '这张图没能显示出来';
    hintEl.hidden = false;
  };
  imageEl.src = dataUrl;
}

try {
  window.stashPreview.onOpen(showPayload);
} catch { /* 预载没接上时，图加载不出来也只留空画面，不抛到页面外。 */ }

closeBtn.addEventListener('click', requestClose);
zoomInBtn.addEventListener('click', () => { const { x, y } = centerOffset(); zoomAt(view.scale * ZOOM_STEP, x, y); });
zoomOutBtn.addEventListener('click', () => { const { x, y } = centerOffset(); zoomAt(view.scale / ZOOM_STEP, x, y); });
zoomResetBtn.addEventListener('click', resetView);

stageEl.addEventListener('wheel', event => {
  event.preventDefault();
  const { x, y, rect } = centerOffset();
  const factor = event.deltaY < 0 ? ZOOM_STEP : 1 / ZOOM_STEP;
  zoomAt(view.scale * factor, event.clientX - rect.left - x, event.clientY - rect.top - y);
}, { passive: false });

stageEl.addEventListener('pointerdown', event => {
  if (event.button !== 0) return;
  if (!stageEl.classList.contains('pannable')) return;
  view.dragging = true; view.moved = false;
  view.startX = event.clientX; view.startY = event.clientY;
  view.originX = view.x; view.originY = view.y;
  stageEl.classList.add('dragging');
  try { stageEl.setPointerCapture?.(event.pointerId); } catch { /* 没捕获也能拖。 */ }
});

stageEl.addEventListener('pointermove', event => {
  if (!view.dragging) return;
  const dx = event.clientX - view.startX;
  const dy = event.clientY - view.startY;
  if (Math.abs(dx) + Math.abs(dy) > 4) view.moved = true;
  view.x = view.originX + dx;
  view.y = view.originY + dy;
  applyView();
});

function stopDrag() {
  if (!view.dragging) return;
  view.dragging = false;
  // 用时间戳防拖完松手那一下的 click 被误当成点空白关窗。
  if (view.moved) view.lastDragAt = Date.now();
  stageEl.classList.remove('dragging');
}
stageEl.addEventListener('pointerup', stopDrag);
stageEl.addEventListener('pointercancel', stopDrag);

stageEl.addEventListener('dblclick', event => {
  event.preventDefault();
  if (view.scale > 1.02) resetView();
  else {
    const { rect } = centerOffset();
    zoomAt(2, event.clientX - rect.left - rect.width / 2, event.clientY - rect.top - rect.height / 2);
  }
});

window.addEventListener('keydown', event => {
  if (event.key === 'Escape') {
    event.preventDefault();
    requestClose();
  }
});

resetView();
