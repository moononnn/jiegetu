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
canvas.width = Math.max(1, Math.round(origin.width));
canvas.height = Math.max(1, Math.round(origin.height));

const pull = () => (globalThis.video?.cursor ? globalThis.video.cursor() : null);
const map = (x, y) => [x - origin.x, y - origin.y];
const effects = createCursorEffects({ pull, map });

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

let raf = 0;
function frame() {
  ctx.clearRect(0, 0, canvas.width, canvas.height);
  effects.paint(ctx);
  report();
  raf = requestAnimationFrame(frame);
}
raf = requestAnimationFrame(frame);

window.addEventListener('beforeunload', () => {
  cancelAnimationFrame(raf);
  effects.stop();
});
