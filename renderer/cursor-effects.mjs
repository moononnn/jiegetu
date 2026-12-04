// 光标叠加：光带 + 点击烟花 + 滚轮箭头 + 按键标签。参数与 GIF 录制（wgc-record.exe）那套一致，
// 用 canvas 2D 画，抗锯齿交给浏览器。录制画面与屏幕叠加层共用这一份。
// map(x, y) 负责把光标屏幕坐标换成画布坐标，由调用方决定怎么换算。

// 按键标签：追踪程序给「当前按住的 VK 列表 + 变化序号」，这里只负责排成 Ctrl + S 这个样子
// 并画成小胶囊。名字表与 native/cursor-tracker.cs、native/wgc-capture.cs 的 KeyFeed 一致，
// 改一处就得改三处。
const MODIFIERS = new Map([
  [0x11, 'Ctrl'], [0xa2, 'Ctrl'], [0xa3, 'Ctrl'],
  [0x10, 'Shift'], [0xa0, 'Shift'], [0xa1, 'Shift'],
  [0x12, 'Alt'], [0xa4, 'Alt'], [0xa5, 'Alt'],
  [0x5b, 'Win'], [0x5c, 'Win'],
]);
const MOD_RANK = { Ctrl: 0, Shift: 1, Alt: 2, Win: 3 };
const NAMED = new Map([
  [0x08, 'Backspace'], [0x09, 'Tab'], [0x0d, 'Enter'], [0x13, 'Pause'], [0x14, 'CapsLock'],
  [0x1b, 'Esc'], [0x20, 'Space'], [0x21, 'PageUp'], [0x22, 'PageDown'], [0x23, 'End'], [0x24, 'Home'],
  [0x25, '←'], [0x26, '↑'], [0x27, '→'], [0x28, '↓'],
  [0x2c, 'PrintScreen'], [0x2d, 'Insert'], [0x2e, 'Delete'], [0x5d, 'Menu'],
  [0x90, 'NumLock'], [0x91, 'ScrollLock'],
  [0xba, ';'], [0xbb, '='], [0xbc, ','], [0xbd, '-'], [0xbe, '.'], [0xbf, '/'], [0xc0, '`'],
  [0xdb, '['], [0xdc, '\\'], [0xdd, ']'], [0xde, "'"],
  [0x6a, 'Num *'], [0x6b, 'Num +'], [0x6d, 'Num -'], [0x6e, 'Num .'], [0x6f, 'Num /'],
]);
const KEY_MAX = 4;              // 一屏最多几个键帽，再多就折成「…」
const KEY_HOLD_MS = 600;       // 松手后再留多久
const KEY_FADE_MS = 260;       // 尾巴上淡出的时长
// 键帽样式：手帐风的纸胶带——每个键一段和纸胶带，两端做撕口，各自微微歪着贴。
// 修饰键用淡草绿胶带，普通键用牛皮纸米黄；字是深褐墨色。
// 尺寸跟着录制面积走：短边 470px 算 1 倍，小的不低于 0.85，大的封顶 1.9。
// 参数与 native/wgc-capture.cs 的 KeyLabel 一致，改一处就得两边一起改。
const CAP_BASE_H = 34;         // 1 倍时的胶带高
const CAP_SCALE_REF = 470;     // 短边到这个尺寸算 1 倍
const CAP_SCALE_MIN = 0.85;
const CAP_SCALE_MAX = 1.9;
const CAP_TILT = 1.4;          // 每段各自歪一点，左右交替
const CAP_FONT_STACK = '"Segoe Print", "Ink Free", "KaiTi", "Microsoft YaHei UI", sans-serif';
const CAP_TAPE = 'rgba(240,224,187,0.96)';      // 牛皮纸米黄胶带
const CAP_TAPE_MOD = 'rgba(190,216,188,0.95)';  // 淡草绿胶带，给修饰键
const CAP_EDGE = 'rgba(112,90,56,0.46)';        // 胶带边缘：奶油底上也分得开
const CAP_INK = 'rgba(58,48,36,0.97)';          // 牛皮纸墨色
const CAP_SHADOW = 'rgba(58,44,24,0.32)';       // 胶带投在纸面上的淡影

// 一个 VK 码给人看的名字；不认识的返回空字符串（宁可不显示，也不要在画面上打乱码）。
export function keyName(vk) {
  if (!Number.isFinite(vk)) return '';
  if (MODIFIERS.has(vk)) return MODIFIERS.get(vk);
  if (NAMED.has(vk)) return NAMED.get(vk);
  if (vk >= 0x41 && vk <= 0x5a) return String.fromCharCode(vk);
  if (vk >= 0x30 && vk <= 0x39) return String.fromCharCode(vk);
  if (vk >= 0x60 && vk <= 0x69) return `Num ${vk - 0x60}`;
  if (vk >= 0x70 && vk <= 0x87) return `F${vk - 0x6f}`;
  return '';
}

// 按住的一组键排成一颗颗键帽：修饰键在前按固定次序，其余按按下顺序。
// 每项 { name, mod }，mod 为真就是修饰键（字用草绿区分）。
export function keyCaps(held) {
  if (!Array.isArray(held)) return [];
  const mods = [], others = [], seen = new Set();
  for (const vk of held) {
    const name = keyName(vk);
    if (!name || seen.has(name)) continue;
    seen.add(name);
    if (Object.prototype.hasOwnProperty.call(MOD_RANK, name)) mods.push({ name, mod: true });
    else others.push({ name, mod: false });
  }
  mods.sort((a, b) => MOD_RANK[a.name] - MOD_RANK[b.name]);
  const list = mods.concat(others);
  if (list.length > KEY_MAX) return list.slice(0, KEY_MAX).concat([{ name: '…', mod: false }]);
  return list;
}

// 同一组键的纯文字形式「Ctrl + Shift + S」，给日志和测试用。
export function keyCombo(held) {
  return keyCaps(held).map(cap => cap.name).join(' + ');
}

export function createCursorEffects({ pull, map, deps = {} }) {
  const LIFE = 560, TAPER_PX = 120, RADIUS = 2.2, SUBDIV = 6;
  const PULSE_LIFE = 620, SPREAD = 44;
  // 滚轮箭头：同一支青绿、圆头、跟光带一样细。存在感靠五样东西撑着：
  // ① 尺寸比光带粗一档，出现时先大 42% 再 200ms 弹回；
  // ② 沿滚动方向冲出去 12px（运动比尺寸好使）；
  // ③ 青绿外面压一圈深墨绿边：浅色底看深边、深色底看青绿，两边都不会漏；
  // ④ 200ms 一个周期的闪烁：亮 100ms、暗 100ms。GIF 是 10FPS，帧间隔 100ms 正好半个周期，
  //    录出来就是稳定的“隔帧亮一次”；颜色偏素的画面上靠亮度起伏抓眼。
  // ⑤ 只要还在接着滚就一直保持满亮（合并窗口 400ms），停手才开始淡。
  // 指针右上方 15/-17 是给它腾的位置，避开指针图形本身。
  const WHEEL_DELTA = 120, ARROW_LIFE = 700, ARROW_MERGE_MS = 400;
  const ARROW_DX = 15, ARROW_DY = -17, ARROW_LINE = 3.2;
  // V 形的张角：两翼水平展开的倍数（相对臂长）。1.20 约 85°，接近直角翼，看着比原来开。
  const ARROW_WING = 1.20;
  const ARROW_POP = 12, ARROW_POP_MS = 140, ARROW_SNAP_MS = 200, ARROW_SNAP = 0.42;
  const ARROW_BEAT_MS = 200;
  const ARROW_EDGE = '12,74,58';
  const INK = '95,174,134';
  // 拖动：按住左/右键时轨迹换成点击粒子那一族的颜色，线宽同时乘 DRAG_WIDEN。
  // 只换颜色不够：暖色壁纸（木纹、橘调）上朱砂会有点闷，粗细一起变才读得出来。
  // 空手仍是原来那支淡青绿；左键紫、右键朱砂，三个色相在色环上基本三等分，三键一起用也不会混。
  const TRAIL_NONE = 'rgba(95,174,134,0.95)';
  const TRAIL_DRAG = {
    left: 'rgba(139,92,246,0.95)',
    right: 'rgba(217,62,43,0.95)',
    middle: 'rgba(237,233,220,0.95)',
  };
  const DRAG_WIDEN = 1.25;
  const clock = deps.clock || (() => performance.now());
  if (typeof pull !== 'function' || typeof map !== 'function') return { paint() {}, stop() {} };
  const trail = [], pulses = [], arrows = [];
  // 最近一次采到的指针状态。绘制时拿它把轨迹头部补到指针当前位置。
  let latest = null;
  const down = { left: false, right: false, middle: false };
  // 按键标签：位置钉在按下那一拍的指针处（不跟着手跑），按住期间一直亮，松手后再留 600ms。
  const label = { caps: [], x: 0, y: 0, until: 0 };
  const seenKeys = { seq: null };
  // 追踪程序给的滚轮是单调累计值，这里只记上一次读到多少，两次之差就是这段滚了多少。
  const seenWheel = { y: null, x: null };
  const rand = (seed, index) => {
    let h = Math.imul(seed ^ Math.imul(index, 374761393), 668265263);
    h = Math.imul(h ^ (h >>> 13), 1274126177);
    return ((h ^ (h >>> 16)) >>> 0) / 4294967295;
  };
  const widthAt = (tail, age) => {
    if (age >= LIFE) return 0;
    const time = 1 - (age / LIFE) ** 2;
    const length = Math.min(1, Math.max(0, tail) / TAPER_PX);
    return Math.max(0, Math.min(time, 1 - (1 - length) ** 4));
  };
  const quad = (a, b, c, t) => (1 - t) * (1 - t) * a + 2 * (1 - t) * t * b + t * t * c;
  // 滚轮：没有“按住”状态，只能从累计值看增量。同方向连着滚就并成一支，不刷一排。
  function readWheel(axis, total, x, y, t) {
    if (!Number.isFinite(total)) return;
    const previous = seenWheel[axis];
    seenWheel[axis] = total;
    if (previous === null) return;
    const delta = total - previous;
    if (!delta) return;
    const dir = delta > 0 ? 1 : -1;
    const steps = Math.min(6, Math.abs(delta) / WHEEL_DELTA);
    const last = arrows[arrows.length - 1];
    if (last && last.axis === axis && last.dir === dir && t - last.t < ARROW_MERGE_MS) {
      last.steps = Math.min(6, last.steps + steps);
      last.t = t;
      return;
    }
    arrows.push({ axis, dir, steps, x, y, t, born: t });
  }

  // 这一拍按住的是哪个键；左右同时按算左（左手主操作），三键都不按就是空手。
  function pressKind(state) {
    if (state.left) return 'left';
    if (state.right) return 'right';
    if (state.middle) return 'middle';
    return 'none';
  }

  function sample() {
    let pending;
    try { pending = Promise.resolve(pull()); } catch { return; }
    pending.then(state => {
      if (!state || !Number.isFinite(state.x) || !Number.isFinite(state.y)) return;
      latest = state;
      const t = clock();
      // 采样不看 visible：输入框、编辑器里会把系统光标藏起来，换成自绘的 I 形光标，
      // 那时 visible=0 但位置一直在变。以前这里拦了一下，结果轨迹留在光标隐藏前的位置，
      // 跟指针分家了（2026-12-04 她录视频看到的「错位」）。
      {
        const active = pressKind(state);
        let last = trail[trail.length - 1];
        // 按下与松开那一拍先补一个点：颜色的切换就落在按键发生的位置，
        // 不用等下一次采样（否则快拖时前面会留一小截旧颜色）。
        if (last && last.kind !== active) {
          trail.push({
            x: last.x + (state.x - last.rx) * 0.75,
            y: last.y + (state.y - last.ry) * 0.75,
            rx: state.x, ry: state.y, t, kind: active,
          });
          last = trail[trail.length - 1];
        }
        if (!last || Math.hypot(state.x - last.rx, state.y - last.ry) >= 1.2) {
          const sx = last ? last.x + (state.x - last.rx) * 0.75 : state.x;
          const sy = last ? last.y + (state.y - last.ry) * 0.75 : state.y;
          trail.push({ x: sx, y: sy, rx: state.x, ry: state.y, t, kind: active });
        }
      }
      for (const kind of ['left', 'right', 'middle']) {
        if (state[kind] && !down[kind]) pulses.push({ x: state.x, y: state.y, t, kind, seed: (Math.random() * 1e9) | 0 });
        down[kind] = Boolean(state[kind]);
      }
      readWheel('y', state.wheelV, state.x, state.y, t);
      readWheel('x', state.wheelH, state.x, state.y, t);
      readKeys(state, t);
      while (trail.length && t - trail[0].t > LIFE) trail.shift();
      for (let i = pulses.length - 1; i >= 0; i -= 1) if (t - pulses[i].t > PULSE_LIFE) pulses.splice(i, 1);
      for (let i = arrows.length - 1; i >= 0; i -= 1) if (t - arrows[i].t > ARROW_LIFE) arrows.splice(i, 1);
    }).catch(() => {});
  }
  // 按键：序号变了才算换了一组键，换组时把标签挪到当前指针处。
  function readKeys(state, t) {
    const keys = state.keys;
    if (!keys || typeof keys !== 'object') return;
    const held = Array.isArray(keys.held) ? keys.held : [];
    const caps = keyCaps(held);
    const changed = keys.seq !== seenKeys.seq;
    seenKeys.seq = keys.seq;
    if (caps.length) {
      if (changed || !sameCaps(caps, label.caps)) {
        label.caps = caps;
        label.x = state.x;
        label.y = state.y;
      }
      // 还按着就一直续命，松手后靠这条时间到点淡出。
      label.until = t + KEY_HOLD_MS;
    }
  }

  function sameCaps(a, b) {
    if (a.length !== b.length) return false;
    for (let i = 0; i < a.length; i += 1) if (a[i].name !== b[i].name) return false;
    return true;
  }

  // 按录制面积算尺寸：短边越大胶带越大，不然大画布里根本看不见。
  function capMetrics(width, height) {
    const shortSide = Math.min(width > 1 ? width : CAP_SCALE_REF, height > 1 ? height : CAP_SCALE_REF);
    const scale = Math.min(CAP_SCALE_MAX, Math.max(CAP_SCALE_MIN, shortSide / CAP_SCALE_REF));
    const h = Math.round(CAP_BASE_H * scale);
    return {
      h,
      font: `600 ${Math.round(h * 0.5)}px ${CAP_FONT_STACK}`,
      padX: Math.round(h * 0.38),
      minW: Math.round(h * 0.87),
      gap: Math.max(3, Math.round(h * 0.1)),
    };
  }

  // 键帽排版：先量每个键的字宽，再算整组宽。字宽靠 ctx.measureText，没有就按字数估。
  function capLayout(ctx, caps, m) {
    ctx.font = m.font;
    const items = [];
    let total = 0;
    for (let i = 0; i < caps.length; i += 1) {
      const text = caps[i].name;
      const measured = typeof ctx.measureText === 'function' ? ctx.measureText(text).width : text.length * 8;
      const w = Math.max(m.minW, Math.round(measured + m.padX * 2));
      if (i) total += m.gap;
      items.push({ text, mod: caps[i].mod, w, x: total });
      total += w;
    }
    return { items, width: total, height: m.h };
  }

  // 手帐风纸胶带：一段胶带就是一颗键，两端做三四个小尖，像手撕下来的。
  // 键间不画「+」，靠 3px 的缝和各自那点歪角分组。
  function paintKeys(ctx, now) {
    const life = now - label.until;
    if (!label.caps.length || life > KEY_FADE_MS) return;
    const fade = life <= 0 ? 1 : Math.max(0, 1 - life / KEY_FADE_MS);
    const [bx, by] = map(label.x, label.y);
    const width = ctx.canvas?.width || 0, height = ctx.canvas?.height || 0;
    // 不再因为指针跑到帧外就不画：位置会被夹回画面里，按键照样看得见。
    ctx.save();
    ctx.globalAlpha = fade;
    const m = capMetrics(width, height);
    const box = capLayout(ctx, label.caps, m);
    // 先试右下，放不下就翻到左侧/上方，总在画布里面。
    const offX = Math.round(m.h * 0.6), offY = Math.round(m.h * 0.66);
    let x = Math.round(bx) + offX, y = Math.round(by) + offY;
    if (width > 1 && x + box.width > width - 4) x = Math.round(bx) - offX - box.width;
    if (height > 1 && y + box.height > height - 4) y = Math.round(by) - offY - box.height;
    // 指针贴着画面边时翻一次也未必放得下，最后再夹回画面里，不然直接跑出帧外看不见。
    if (width > 1) x = Math.min(Math.max(4, x), Math.max(4, width - box.width - 4));
    if (height > 1) y = Math.min(Math.max(4, y), Math.max(4, height - box.height - 4));
    ctx.textAlign = 'center';
    ctx.textBaseline = 'middle';
    for (let i = 0; i < box.items.length; i += 1) {
      const item = box.items[i];
      const cx = x + item.x + item.w / 2;
      const cy = y + box.height / 2;
      const deg = (i % 2 ? CAP_TILT * 0.93 : -CAP_TILT) * Math.PI / 180;
      ctx.save();
      ctx.translate(cx, cy);
      ctx.rotate(deg);
      const halfW = item.w / 2, halfH = box.height / 2;
      // 胶带本体：影子只在这一层打。
      ctx.save();
      ctx.shadowColor = CAP_SHADOW;
      ctx.shadowBlur = Math.max(4, Math.round(m.h * 0.2));
      ctx.shadowOffsetY = Math.max(1.5, m.h * 0.06);
      ctx.fillStyle = item.mod ? CAP_TAPE_MOD : CAP_TAPE;
      tapePath(ctx, -halfW, -halfH, item.w, box.height, m.h);
      ctx.fill();
      ctx.restore();
      // 边缘：奶油底上胶带和背景差不多亮，靠这一圈把它勾出来。
      ctx.strokeStyle = CAP_EDGE;
      ctx.lineWidth = Math.max(1, m.h * 0.035);
      tapePath(ctx, -halfW, -halfH, item.w, box.height, m.h);
      ctx.stroke();
      ctx.fillStyle = CAP_INK;
      if (typeof ctx.fillText === 'function') ctx.fillText(item.text, 0, Math.round(m.h * 0.03));
      ctx.restore();
    }
    ctx.restore();
  }

  // 胶带轮廓：左右两端各三对小尖（撕口），上下是直的。
  function tapePath(ctx2, x, y, w, h, size) {
    const teeth = 3, step = h / (teeth * 2);
    const notch = Math.max(2.5, size * 0.09);
    const inset = Math.max(3, size * 0.1);
    ctx2.beginPath();
    ctx2.moveTo(x + inset, y);
    ctx2.lineTo(x + w - inset, y);
    for (let i = 0; i < teeth * 2; i += 1) {
      ctx2.lineTo(x + w - inset + (i % 2 ? notch : 0), y + step * (i + 1));
    }
    ctx2.lineTo(x + w - inset, y + h);
    ctx2.lineTo(x + inset, y + h);
    for (let i = 0; i < teeth * 2; i += 1) {
      ctx2.lineTo(x + inset - (i % 2 ? notch : 0), y + h - step * (i + 1));
    }
    ctx2.closePath();
  }

  const timer = setInterval(sample, 20);
  timer.unref?.();

  // 轨迹的头部要贴着指针。只画采样点的话，隔着一次采样加一帧绘制，头会明显落在指针后面，
  // 看起来就是慢半拍。所以最后一段临时补一个「当前指针」点（不入 trail）。
  // 距离太远（甩鼠标、切窗口）就不补，宁愿断开也不要拉一条长直线。
  const HEAD_GAP_MAX = 220;
  function paintTrail(ctx, now) {
    if (trail.length < 2) return;
    const pts = trail.slice();
    const tail = pts[pts.length - 1];
    if (latest) {
      const gap = Math.hypot(latest.x - tail.rx, latest.y - tail.ry);
      if (gap > 0.8 && gap < HEAD_GAP_MAX) {
        pts.push({ x: latest.x, y: latest.y, rx: latest.x, ry: latest.y, t: now, kind: pressKind(latest) });
      }
    }
    const cum = [0];
    for (let i = 1; i < pts.length; i += 1) {
      cum.push(cum[i - 1] + Math.hypot(pts[i].x - pts[i - 1].x, pts[i].y - pts[i - 1].y));
    }
    const total = cum[cum.length - 1];
    if (total < 0.5) return;
    ctx.save();
    ctx.lineCap = 'round';
    let sx = pts[0].x, sy = pts[0].y;
    for (let i = 0; i < pts.length - 1; i += 1) {
      const kind = pts[i].kind || 'none';
      // 段与段之间是硬接：按键那一下本来就是一个明确的分界，圆头收尾让接缝看着自然。
      ctx.strokeStyle = kind === 'none' ? TRAIL_NONE : (TRAIL_DRAG[kind] || TRAIL_NONE);
      const widen = kind === 'none' ? 1 : DRAG_WIDEN;
      const ax = pts[i].x, ay = pts[i].y;
      const bx = (pts[i].x + pts[i + 1].x) / 2, by = (pts[i].y + pts[i + 1].y) / 2;
      for (let k = 0; k < SUBDIV; k += 1) {
        const t0 = k / SUBDIV, t1 = (k + 1) / SUBDIV;
        const tailDistance = total - (cum[i] + (cum[i + 1] - cum[i]) * t1);
        const width = 2 * RADIUS * widen * widthAt(tailDistance, now - pts[i].t);
        if (width < 0.5) continue;
        const a = map(quad(sx, ax, bx, t0), quad(sy, ay, by, t0));
        const b = map(quad(sx, ax, bx, t1), quad(sy, ay, by, t1));
        ctx.lineWidth = width;
        ctx.beginPath();
        ctx.moveTo(a[0], a[1]);
        ctx.lineTo(b[0], b[1]);
        ctx.stroke();
      }
      sx = bx; sy = by;
    }
    ctx.restore();
  }

  // 点击烟花：左紫、右朱砂、中米白。左键的紫比候选图里那支提亮了一档（7C4DFF → 8B5CF6），
  // 深色壁纸上不至于发闷，在奶油底上也仍然压得住。
  const COLOURS = {
    left: ['rgba(139,92,246,', 'rgba(199,184,255,'],
    right: ['rgba(217,62,43,', 'rgba(255,136,115,'],
    middle: ['rgba(232,228,216,', 'rgba(255,255,250,'],
  };
  function paintPulses(ctx, now) {
    for (const p of pulses) {
      const age = (now - p.t) / PULSE_LIFE;
      if (age < 0 || age >= 1) continue;
      const ease = 1 - (1 - age) ** 4;
      const fade = (1 - age) ** 1.1;
      const [cx, cy] = map(p.x, p.y);
      const [ink, light] = COLOURS[p.kind] || COLOURS.left;
      const bloom = age / 0.35;
      if (bloom < 1) {
        ctx.fillStyle = ink + ((1 - bloom) * (0.26 + rand(p.seed, 801) * 0.14)).toFixed(3) + ')';
        ctx.beginPath();
        ctx.arc(cx, cy, 4 + rand(p.seed, 800) * 4.5 + bloom * 8, 0, Math.PI * 2);
        ctx.fill();
      }
      const count = 8 + Math.floor(rand(p.seed, 900) * 7);
      for (let k = 0; k < count; k += 1) {
        const angle = (2 * Math.PI * k) / count + (rand(p.seed, k) - 0.5) * 0.9;
        const reach = SPREAD * (0.32 + rand(p.seed, k + 64) * 1);
        const dist = reach * ease;
        const cos = Math.cos(angle), sin = Math.sin(angle);
        const radius = (1.8 + rand(p.seed, k + 128) * 1.6) * (1 - age * 0.6);
        const alpha = fade * 0.95;
        ctx.fillStyle = (rand(p.seed, k + 192) > 0.5 ? light : ink) + alpha.toFixed(3) + ')';
        for (let t = 1; t <= 2; t += 1) {
          const back = dist - t * 4;
          if (back < 0) break;
          ctx.beginPath();
          ctx.arc(cx + cos * back, cy + sin * back, Math.max(0.4, radius * (1 - t * 0.26)), 0, Math.PI * 2);
          ctx.globalAlpha = 1 - t * 0.4;
          ctx.fill();
          ctx.globalAlpha = 1;
        }
        ctx.beginPath();
        ctx.arc(cx + cos * dist, cy + sin * dist, Math.max(0.5, radius), 0, Math.PI * 2);
        ctx.fill();
      }
    }
  }

  // 滚轮箭头：两笔圆头折线拼一个 V。从后往前依次是拖影、外光、主线、白芯，
  // 四层里真正抓眼的是白芯那一下和沿方向的位移，外光只是背景亮时兼个保险。
  function paintArrows(ctx, now) {
    for (const a of arrows) {
      const age = (now - a.t) / ARROW_LIFE;
      if (age < 0 || age >= 1) continue;
      const fade = age < 0.55 ? 1 : (1 - (age - 0.55) / 0.45) ** 1.8;
      const grown = Math.min(1, (now - a.born) / 110);
      const snap = Math.max(0, 1 - (now - a.born) / ARROW_SNAP_MS);
      // 闪：0→1→0，亮 100ms 暗 100ms。
      const beat = Math.max(0, Math.sin(((now - a.born) / ARROW_BEAT_MS) * Math.PI * 2));
      const arm = (7.2 + Math.min(a.steps, 4) * 1.1) * (0.8 + 0.2 * grown) * (1 + ARROW_SNAP * snap * snap) * (1 + 0.08 * beat);
      const pop = 1 - (1 - Math.min(1, (now - a.born) / ARROW_POP_MS)) ** 3;
      const drift = ARROW_POP * pop * a.dir;
      // 亮的那一拍从青绿推到近白绿：颜色偏素的画面上只有亮度差才胉得出来。
      const litR = Math.round(95 + 119 * beat);
      const litG = Math.round(174 + 81 * beat);
      const litB = Math.round(134 + 100 * beat);
      const [bx, by] = map(a.x, a.y);
      const cx = bx + ARROW_DX + (a.axis === 'x' ? drift : 0);
      const cy = by + ARROW_DY - (a.axis === 'y' ? drift : 0);
      const angle = a.axis === 'y'
        ? (a.dir > 0 ? 0 : Math.PI)
        : (a.dir > 0 ? Math.PI / 2 : -Math.PI / 2);
      ctx.save();
      ctx.translate(cx, cy);
      ctx.rotate(angle);
      ctx.lineCap = 'round';
      ctx.lineJoin = 'round';
      // 折线路径：旋转后尖朝 -y，两翼往 +y 两侧张开。
      const chevron = size => {
        ctx.beginPath();
        ctx.moveTo(-size * ARROW_WING, size * 0.32);
        ctx.lineTo(0, -size);
        ctx.lineTo(size * ARROW_WING, size * 0.32);
      };
      // 拖影：落后一截、小一号、淡，滚得快时像被拉出一道残影。
      ctx.save();
      ctx.translate(0, arm * 0.85);
      ctx.strokeStyle = `rgba(${INK},${(0.26 * fade).toFixed(3)})`;
      ctx.lineWidth = ARROW_LINE * 0.7;
      chevron(arm * 0.6);
      ctx.stroke();
      ctx.restore();
      // 外光：宽一倍、很淡，浅色桌面上也看得见；闪的时候跟着涨一圈。
      ctx.strokeStyle = `rgba(${INK},${((0.22 + 0.34 * beat) * fade).toFixed(3)})`;
      ctx.lineWidth = ARROW_LINE + 3.2 + 3.5 * beat;
      chevron(arm);
      ctx.stroke();
      // 深墨绿描边：浅色底靠它把轮廓拉开，深色底靠上面的青绿。
      ctx.strokeStyle = `rgba(${ARROW_EDGE},${(0.46 * fade).toFixed(3)})`;
      ctx.lineWidth = ARROW_LINE + 2.2;
      chevron(arm);
      ctx.stroke();
      // 主线：颜色跟着闪。
      ctx.strokeStyle = `rgba(${litR},${litG},${litB},${(0.96 * fade).toFixed(3)})`;
      ctx.lineWidth = ARROW_LINE;
      chevron(arm);
      ctx.stroke();
      ctx.restore();
    }
  }

  return {
    paint(ctx, frameNow) {
      const now = frameNow ?? clock();
      try { paintTrail(ctx, now); paintArrows(ctx, now); paintPulses(ctx, now); paintKeys(ctx, now); }
      catch { /* 叠加失败不影响画面本身。 */ }
    },
    stop() {
      clearInterval(timer);
      trail.length = 0; pulses.length = 0; arrows.length = 0;
      label.caps = []; label.until = 0; seenKeys.seq = null;
    },
  };
}
