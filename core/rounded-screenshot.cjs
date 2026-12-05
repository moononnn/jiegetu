'use strict';

// Electron 的位图使用预乘透明度；边缘像素必须四个通道一起乘覆盖率。
function roundScreenshotBitmap(bitmap, width, height) {
  if (!Number.isSafeInteger(width) || !Number.isSafeInteger(height) || width < 1 || height < 1 ||
      bitmap?.length !== width * height * 4) throw new Error('截图像素尺寸不匹配');
  const radius = Math.min(24, Math.min(width, height) / 30);
  const radiusSquared = radius * radius;
  const edge = Math.ceil(radius);
  for (let y = 0; y < edge; y += 1) {
    for (let x = 0; x < edge; x += 1) {
      // 只采四角，每像素取 16 个子点，避免透明边缘锯齿。
      let hits = 0;
      for (let sy = 0; sy < 4; sy += 1) {
        for (let sx = 0; sx < 4; sx += 1) {
          const dx = Math.max(0, radius - x - (sx + 0.5) / 4);
          const dy = Math.max(0, radius - y - (sy + 0.5) / 4);
          if (dx * dx + dy * dy <= radiusSquared) hits += 1;
        }
      }
      if (hits === 16) continue;
      // 左上角覆盖率镜像到另外三个角。超小图四角可能重合，不重复乘。
      for (const row of y === height - 1 - y ? [y] : [y, height - 1 - y]) {
        for (const col of x === width - 1 - x ? [x] : [x, width - 1 - x]) {
          const offset = (row * width + col) * 4;
          for (let c = 0; c < 4; c += 1) bitmap[offset + c] = Math.round(bitmap[offset + c] * hits / 16);
        }
      }
    }
  }
  return bitmap;
}

module.exports = { roundScreenshotBitmap };
