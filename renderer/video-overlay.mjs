// 屏幕叠加层：录制那几十秒把光带和烟花画在选区上，屏幕上看得到、采集看不到。
// 画布按选区物理像素开（窗口 DIP 宽 × 缩放 = 物理宽，CSS 拉满后 1:1 映射），
// 所以光标物理坐标直接减选区物理原点就是画布坐标，不需要再乘采集缩放。
import { createCursorEffects } from './cursor-effects.mjs';

const canvas = document.getElementById('overlay-canvas');
const ctx = canvas.getContext('2d');
const params = new URLSearchParams(location.search);
const origin = {
  x: Number(params.get('x')) || 0,
  y: Number(params.get('y')) || 0,
  width: Number(params.get('w')) || 1,
  height: Number(params.get('h')) || 1,
};

const bridge = globalThis.video;
const pull = () => (bridge?.cursor ? bridge.cursor() : null);
const map = (x, y) => [x - origin.x, y - origin.y];
// 推送优先：主进程每测到一拍就直接送过来，带它自己的测得时刻。
// 接得上推送就不再 3ms 拉一次，两路同跑只是白算。
const effects = createCursorEffects({ pull, map, deps: { manual: typeof bridge?.onCursor === 'function' } });
let raf = 0;
let started = false;

// 备录阶段叠加层窗是隐藏的：不先开画布、不跑逐帧清屏，免得全屏选区时白白重画一整块 4K 透明画布。
// 真正开录显示时由主进程调 startVideoOverlayEffects（或第一拍光标推送）再启动。
function start() {
  if (started) return;
  started = true;
  canvas.width = Math.max(1, Math.round(origin.width));
  canvas.height = Math.max(1, Math.round(origin.height));
  raf = requestAnimationFrame(frame);
}
globalThis.startVideoOverlayEffects = start;

if (typeof bridge?.onCursor === 'function') {
  bridge.onCursor(state => { if (state) { start(); effects.push(state, state.at); } });
}

// 诊断：把窗口实际边界和画布尺寸报给主进程，位置不对时一眼看出偏在哪。
let reported = false;
function report() {
  if (reported) return;
  reported = true;
  globalThis.video?.overlayReady?.({
    canvas: [canvas.width, canvas.height], origin: [origin.x, origin.y],
    css: [canvas.clientWidth, canvas.clientHeight], dpr: window.devicePixelRatio,
    view: [window.innerWidth, window.innerHeight],
  });
}

function frame() {
  ctx.clearRect(0, 0, canvas.width, canvas.height);
  effects.paint(ctx);
  report();
  raf = requestAnimationFrame(frame);
}

window.addEventListener('beforeunload', () => {
  cancelAnimationFrame(raf);
  effects.stop();
});
