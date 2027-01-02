// 固定装饰检测（试验）：只报出“屏幕固定、紧凑、颜色/边缘明显”的装饰块位置，不改像素。
// 判据：同屏幕坐标跨帧不动（内容在滚）+ 块小而紧凑 + 平均饱和度与边缘对比明显胜过周围底纹。
// 不读 DOM、不认具体图样、不做 OCR 或模型推理。

const CELL = 4;
const MIN_MOVE = 8;
const TOL = 4;
const MIN_VOTES = 2;
const MIN_CELLS = 3;
const CELL_SAT = 24;
const CELL_GRAD = 14;
const MEAN_SAT = 30;
const MEAN_GRAD = 12;
const MIN_CONTRAST = 20;
const FILL_MIN = 0.25;
const MAX_W_FRAC = 0.3;
const MAX_H_FRAC = 0.25;
const MAX_INSTANCES = 120;

export function createFixedDecoDetector({ width, height } = {}) {
  if (!Number.isInteger(width) || !Number.isInteger(height) || width < 32 || height < 48) throw new RangeError('装饰检测尺寸无效');
  const cols = Math.ceil(width / CELL), rows = Math.ceil(height / CELL), count = cols * rows;
  const votes = new Uint8Array(count);
  const marks = new Uint8Array(count);
  const seen = new Set();
  const instances = [];
  let prev = null, prevOffset = null, pairs = 0, cleared = false;

  // 每格取 CELL×CELL 的平均色，得到一个轻量采样场，不复制整帧。
  function sample(image) {
    const data = image.data, out = new Uint8Array(count * 3);
    for (let cy = 0; cy < rows; cy++) {
      const y0 = cy * CELL, y1 = Math.min(height, y0 + CELL);
      for (let cx = 0; cx < cols; cx++) {
        const x0 = cx * CELL, x1 = Math.min(width, x0 + CELL);
        let r = 0, g = 0, b = 0, n = 0;
        for (let y = y0; y < y1; y++) {
          for (let x = x0; x < x1; x++) {
            const i = (y * width + x) * 4;
            r += data[i]; g += data[i + 1]; b += data[i + 2]; n++;
          }
        }
        const o = (cy * cols + cx) * 3;
        out[o] = r / n; out[o + 1] = g / n; out[o + 2] = b / n;
      }
    }
    return out;
  }

  function add(box) {
    const key = `${box.left},${box.top},${box.right},${box.bottom}`;
    if (seen.has(key) || instances.length >= MAX_INSTANCES) return;
    seen.add(key);
    instances.push(box);
  }

  // 格子的饱和度与邻格最大通道差直接从采样场算：不另开 sat/grad 数组（每次扫描少两块临时缓冲），
  // 也不在循环里创建闭包；边界用 topCell/bottomCell 限住，与原来的整表数组口径一致。
  function cellSat(cur, idx) {
    const o = idx * 3;
    const r = cur[o], g = cur[o + 1], b = cur[o + 2];
    return Math.max(r, g, b) - Math.min(r, g, b);
  }
  function cellGrad(cur, idx, topCell, bottomCell) {
    const o = idx * 3, r = cur[o], g = cur[o + 1], b = cur[o + 2];
    let d = 0;
    const x = idx % cols, y = (idx - x) / cols;
    if (x > 0) { const p = o - 3; d = Math.max(d, Math.abs(r - cur[p]), Math.abs(g - cur[p + 1]), Math.abs(b - cur[p + 2])); }
    if (x + 1 < cols) { const p = o + 3; d = Math.max(d, Math.abs(r - cur[p]), Math.abs(g - cur[p + 1]), Math.abs(b - cur[p + 2])); }
    if (y > topCell) { const p = o - cols * 3; d = Math.max(d, Math.abs(r - cur[p]), Math.abs(g - cur[p + 1]), Math.abs(b - cur[p + 2])); }
    if (y + 1 < bottomCell) { const p = o + cols * 3; d = Math.max(d, Math.abs(r - cur[p]), Math.abs(g - cur[p + 1]), Math.abs(b - cur[p + 2])); }
    return d;
  }
  function isCellCandidate(cur, idx, topCell, bottomCell) {
    return cellSat(cur, idx) >= CELL_SAT || cellGrad(cur, idx, topCell, bottomCell) >= CELL_GRAD;
  }

  function scan(cur, offset, layout) {
    const topCell = Math.max(0, Math.floor(layout.top / CELL));
    const bottomCell = Math.min(rows, Math.ceil(layout.bottom / CELL));
    // 只清本次会读写的行段：marks 的设置和读取都限在 [topCell, bottomCell) 内。
    marks.fill(0, topCell * cols, bottomCell * cols);
    for (let cy = topCell; cy < bottomCell; cy++) {
      for (let cx = 0; cx < cols; cx++) {
        const idx = cy * cols + cx;
        if (marks[idx] || votes[idx] < MIN_VOTES || !isCellCandidate(cur, idx, topCell, bottomCell)) continue;
        const queue = [idx]; marks[idx] = 1;
        let head = 0, minX = cx, maxX = cx, minY = cy, maxY = cy;
        let sumSat = 0, sumGrad = 0, sumR = 0, sumG = 0, sumB = 0;
        while (head < queue.length) {
          const id = queue[head++], x = id % cols, y = (id - x) / cols;
          if (x < minX) minX = x; if (x > maxX) maxX = x;
          if (y < minY) minY = y; if (y > maxY) maxY = y;
          sumSat += cellSat(cur, id); sumGrad += cellGrad(cur, id, topCell, bottomCell);
          sumR += cur[id * 3]; sumG += cur[id * 3 + 1]; sumB += cur[id * 3 + 2];
          for (let dy = -1; dy <= 1; dy++) for (let dx = -1; dx <= 1; dx++) {
            if (!dx && !dy) continue;
            const nx = x + dx, ny = y + dy;
            if (nx < 0 || nx >= cols || ny < topCell || ny >= bottomCell) continue;
            const n = ny * cols + nx;
            if (marks[n] || votes[n] < MIN_VOTES || !isCellCandidate(cur, n, topCell, bottomCell)) continue;
            marks[n] = 1; queue.push(n);
          }
        }
        const len = queue.length, bw = maxX - minX + 1, bh = maxY - minY + 1;
        if (len < MIN_CELLS) continue;
        if (bw * CELL > width * MAX_W_FRAC || bh * CELL > (layout.bottom - layout.top) * MAX_H_FRAC) continue;
        if (len / (bw * bh) < FILL_MIN) continue;
        const meanSat = sumSat / len, meanGrad = sumGrad / len;
        if (meanSat < MEAN_SAT || meanGrad < MEAN_GRAD) continue;
        // 包围盒外 2 格的一圈底纹平均色：和块内平均色比，太接近就当它是底纹本身。
        let ringN = 0, ringR = 0, ringG = 0, ringB = 0;
        const r0 = Math.max(topCell, minY - 2), r1 = Math.min(bottomCell - 1, maxY + 2);
        const c0 = Math.max(0, minX - 2), c1 = Math.min(cols - 1, maxX + 2);
        for (let y = r0; y <= r1; y++) for (let x = c0; x <= c1; x++) {
          if (x >= minX && x <= maxX && y >= minY && y <= maxY) continue;
          const o = (y * cols + x) * 3;
          ringR += cur[o]; ringG += cur[o + 1]; ringB += cur[o + 2]; ringN++;
        }
        if (!ringN) continue;
        const contrast = Math.max(Math.abs(sumR / len - ringR / ringN), Math.abs(sumG / len - ringG / ringN), Math.abs(sumB / len - ringB / ringN));
        if (contrast < MIN_CONTRAST) continue;
        add({
          left: minX * CELL, right: Math.min(width, (maxX + 1) * CELL),
          top: offset + minY * CELL, bottom: offset + Math.min(height, (maxY + 1) * CELL),
        });
      }
    }
  }

  return {
    // 喂一帧和它的文档偏移（docRow = offset + screenY）；没动够的帧不采样也不计入。
    observe(image, offset, layout) {
      if (cleared || !image || image.width !== width || image.height !== height || !layout || !Number.isFinite(offset)) return;
      if (prev !== null && Math.abs(offset - prevOffset) < MIN_MOVE) return;
      const cur = sample(image);
      if (prev === null) { prev = cur; prevOffset = offset; return; }
      const topCell = Math.max(0, Math.floor(layout.top / CELL));
      const bottomCell = Math.min(rows, Math.ceil(layout.bottom / CELL));
      for (let cy = topCell; cy < bottomCell; cy++) {
        for (let cx = 0; cx < cols; cx++) {
          const idx = cy * cols + cx, o = idx * 3;
          const d = Math.max(Math.abs(cur[o] - prev[o]), Math.abs(cur[o + 1] - prev[o + 1]), Math.abs(cur[o + 2] - prev[o + 2]));
          if (d <= TOL) { if (votes[idx] < 255) votes[idx]++; } else votes[idx] = 0;
        }
      }
      prev = cur; prevOffset = offset; pairs++;
      if (pairs >= MIN_VOTES) scan(cur, offset, layout);
    },
    // 输出已确认的装饰实例（行坐标是成图行）；limit 之外的丢弃。
    report(limit) {
      const lim = Number.isFinite(limit) ? limit : Infinity;
      return instances.filter(b => b.top >= 0 && b.bottom <= lim).sort((a, b) => a.top - b.top || a.left - b.left);
    },
    clear() { cleared = true; prev = null; instances.length = 0; seen.clear(); },
  };
}
