'use strict';
window.videoMaskReady = false;
try {
  // 主进程只交物理数据：显示器帧尺寸与选区像素范围（帧内坐标）。
  const layout = JSON.parse(new URLSearchParams(location.search).get('layout'));
  const frame = layout?.frame, pixels = layout?.pixels;
  const positive = box => Boolean(box) && [box.width, box.height].every(value => Number.isFinite(value) && value > 0);
  if (!positive(frame) || !positive(pixels) ||
      ![pixels.x, pixels.y].every(value => Number.isFinite(value) && value >= 0) ||
      pixels.x + pixels.width > frame.width || pixels.y + pixels.height > frame.height) throw new Error('录制范围无效');
  const width = innerWidth, height = innerHeight;
  if (![width, height].every(value => Number.isSafeInteger(value) && value > 0)) throw new Error('视口无效');
  // 与 scroll-mask 同一条安全带：洞外扩 1px 并向外取整，压暗不渗进取景范围。
  const left = Math.max(0, Math.floor(pixels.x * width / frame.width) - 1);
  const top = Math.max(0, Math.floor(pixels.y * height / frame.height) - 1);
  const right = Math.min(width, Math.ceil((pixels.x + pixels.width) * width / frame.width) + 1);
  const bottom = Math.min(height, Math.ceil((pixels.y + pixels.height) * height / frame.height) + 1);
  if (right - left < 1 || bottom - top < 1) throw new Error('录制范围为空');
  // 圆角跟截图/GIF 的圆角同一公式：半径 = min(24, 短边/30)（按原像素），再投影到当前视口。
  const scale = width / frame.width;
  const radius = Math.min(24, Math.min(pixels.width, pixels.height) / 30) * scale;
  const hole = document.getElementById('hole');
  const box = { left, top, width: right - left, height: bottom - top };
  for (const [key, value] of Object.entries(box)) hole.style[key] = `${value}px`;
  hole.style.borderRadius = `${Math.max(0, radius).toFixed(2)}px`;
  // 只有几何校验通过、样式也确认生效后才铺压暗层；失败时保持透明，不弄一块瞎遮罩。
  if (getComputedStyle(hole).position !== 'fixed') throw new Error('遮罩样式未加载');
  hole.style.boxShadow = '0 0 0 200vmax rgba(10,31,25,.34)';
  window.videoMaskReady = true;
} catch { /* 主进程不依赖就绪标志；失败时本页保持全透明，录制照常。 */ }
