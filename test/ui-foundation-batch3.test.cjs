'use strict';
// 第三批共享视觉基础：编辑窗（图片编辑/批注工作台/GIF 剪辑/视频剪辑）与录制/长图/选区提示。
// 只读文本断言：令牌接入、主按钮、内容层与录制层原样（不碰遮罩/录制范围/叠加层颜色与几何）。
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const R = path.join(__dirname, '..', 'renderer');
const read = name => fs.readFileSync(path.join(R, name), 'utf8');

test('编辑段：编辑窗显式接入，四份编辑器样式只把浅色值指向共享令牌（深色仍由 theme/页内覆盖）', () => {
  assert.match(read('image-editor.css'), /\.image-editor\{--ie-paper:var\(--ui-paper\);--ie-ink:var\(--ui-ink\);--ie-muted:var\(--ui-ink-soft\);--ie-mint:var\(--ui-mint-soft\);--ie-edge:var\(--ui-line-strong\);--ie-focus:var\(--ui-accent\);--ie-line:var\(--ui-line\);--ie-white:var\(--ui-card\)/);
  assert.match(read('image-editor.css'), /button\.ie-primary\{background:var\(--ui-primary\);border-color:transparent;color:var\(--ui-on-primary\)\}/, '图片编辑主按钮走共享薄荷梯度');
  assert.match(read('image-editor.css'), /\.image-editor \.ie-icon\{width:16px;height:16px;flex:none;fill:none;stroke:currentColor;stroke-width:1\.6/, '图标与共享 svg 基线同值（1.6 圆头），所以 data-ui 不改变图标观感');
  const ws = read('workspace.css');
  for (const [name, token] of [['--ws-paper', '--ui-paper'], ['--ws-surface', '--ui-card'], ['--ws-ink', '--ui-ink'], ['--ws-muted', '--ui-ink-soft'], ['--ws-mint', '--ui-mint'], ['--ws-mint-soft', '--ui-mint-soft'], ['--ws-line', '--ui-line'], ['--ws-accent', '--ui-accent'], ['--ws-marks', '--ui-accent']]) {
    assert.ok(ws.includes(`${name}: var(${token});`), `workspace ${name} → ${token}`);
  }
  assert.ok(read('workspace.css').includes('@media (prefers-color-scheme: dark)'), '批注工作台自己的深色块保留不动');
  const ve = read('video-editor.css');
  for (const pair of ['--bg:var(--ui-paper)', '--surface:var(--ui-card)', '--ink:var(--ui-ink)', '--mint:var(--ui-mint)', '--mint-deep:var(--ui-selected-ink)', '--mint-wash:var(--ui-mint-soft)', '--line:var(--ui-line)', '--line-soft:var(--ui-line-soft)', '--hover:var(--ui-hover)', '--focus:var(--ui-accent)']) assert.ok(ve.includes(pair), 'video-editor ' + pair);
  assert.ok(ve.includes('--pink:#b2557a') && ve.includes('--rail:#e2e8e3') && ve.includes('--keep:#cfe6d8') && ve.includes('--play:#17332b'), '剪辑专属色（莓粉/轨道/保留/播放）不动');
  assert.ok(ve.includes('@media (prefers-color-scheme: dark)'), '视频剪辑自己的深色块保留');
  const ge = read('gif-editor.css');
  for (const pair of ['--ge-bg:var(--ui-paper)', '--ge-surface:var(--ui-card)', '--ge-ink:var(--ui-ink)', '--ge-mint:var(--ui-mint)', '--ge-mint-deep:var(--ui-selected-ink)', '--ge-mint-wash:var(--ui-mint-soft)', '--ge-line:var(--ui-line)', '--ge-line-soft:var(--ui-line-soft)', '--ge-hover:var(--ui-hover)']) assert.ok(ge.includes(pair), 'gif-editor ' + pair);
  assert.ok(ge.includes('--ge-pink:#b2557a') && ge.includes('--ge-rail:#e2e8e3'), 'GIF 剪辑专属色不动');
  // 编辑器内容仍是 canvas：共享 svg 基线只到图标（ie-icon），数据按钮/画布选择器没被共享配方接管。
  for (const file of ['image-editor.js', 'workspace.js', 'gif-editor.js']) {
    assert.ok(read(file).includes('canvas'), file + ' 内容画在 canvas 上，不靠 svg 基线');
  }
  assert.ok(/<video|createElement\('video'\)|querySelector\('#video'/.test(read('video-editor.mjs')) || read('video-editor.html').includes('<video'), '视频剪辑内容是 video 元素，不靠 svg 基线');
  assert.ok(read('image-editor.js').includes('ie-icon') && read('image-editor.js').includes('class="ie-icon" viewBox="0 0 24 24"'), '编辑器的 svg 只有图标（ie-icon）');
  for (const html of ['workspace.html', 'video-editor.html']) {
    assert.doesNotMatch(read(html), /<body[^>]*data-ui=/, html + ' 不写 data-ui，共享配方不碰编辑器内部');
  }
});

test('录制/长图段：三条浮条按 AB14 精致化（奶白轻描边、墨绿字、幽灵次操作、薄荷梯度主按钮、14/10/8 圆角），选区只给提示换令牌且 AB14 工具条原样', () => {
  const sb = read('scroll-bar.css');
  assert.ok(sb.includes('--bg:var(--ui-paper)') && sb.includes('--ink:var(--ui-ink)') && sb.includes('--muted:var(--ui-ink-soft)') && sb.includes('--mint:var(--ui-mint-soft)') && sb.includes('--primary:var(--ui-primary)') && sb.includes('--on-primary:var(--ui-on-primary)') && sb.includes('--line:var(--ui-line)') && sb.includes('--accent:var(--ui-accent)'), '长图浮条令牌别名');
  assert.ok(sb.includes('--radius:var(--ui-r-2)') && sb.includes('--radius-sm:var(--ui-r-3)'), '按钮 10 / 缩略框 8 圆角层次');
  assert.ok(sb.includes('box-shadow:inset 0 0 0 1px var(--line-soft)'), '奶白轻描边走内阴影，不占窗几何');
  assert.ok(sb.includes('background:var(--primary);color:var(--on-primary)') && sb.includes('#cancel{flex:1;background:transparent;border-color:var(--line);color:var(--muted)'), '完成是薄荷梯度主按钮，取消是细边次操作');
  assert.ok(sb.includes('button:not(:disabled):hover{filter:brightness(1.05)}') && sb.includes('#viewport{position:absolute;'), '浮条原交互与预览框不动');
  const gr = read('gif-recorder.css');
  assert.ok(gr.includes('--bg:var(--ui-paper)') && gr.includes('--surface:var(--ui-card)') && gr.includes('--primary:var(--ui-primary)') && gr.includes('--line-soft:#b5d9c4') && gr.includes('--accent:var(--ui-accent)'), 'GIF 控制条令牌别名，录制浅绿线保留');
  assert.ok(gr.includes('--panel:var(--ui-r-1)') && gr.includes('--radius:var(--ui-r-3)') && gr.includes('--radius-lg:var(--ui-r-2)'), '预览面板 14 / 主按钮 10 / 小控件 8');
  assert.ok(gr.includes('#record,#preview{box-shadow:inset 0 1px 0 var(--sheen),inset 0 0 0 1px var(--edge)}'), '录制条与预览是奶白轻描边卡片');
  assert.ok(gr.includes('button{flex:0 0 auto;display:inline-flex;align-items:center;justify-content:center;gap:5px;min-height:30px;border:1px solid transparent;border-radius:var(--radius);padding:5px 12px;background:transparent'), '次操作是不堆框的幽灵按钮');
  assert.ok(gr.includes('#copy,#start,#stop{background:var(--primary);color:var(--on-primary);border-color:transparent;border-radius:var(--radius-lg)'), '复制/开始/停止是薄荷梯度主按钮');
  assert.ok(gr.includes('#record .dot{width:8px;height:8px;flex:none;border-radius:50%;background:#4f8f77;opacity:1}') && gr.includes('#discard-gif{background:#f8e7eb;border-color:#ebc9d4;color:#85465c}'), '录制信号色与危险确认态原样');
  assert.ok(gr.includes('#record{flex-direction:row;align-items:center;gap:10px;height:100%;padding:0 14px}') && gr.includes('#record button{min-height:26px;padding:3px 10px;font-size:12.5px}'), '录制条窗几何与点击区不变');
  assert.ok(gr.includes('#preview > .row,#gif-editor .ie-header{--app-region:drag}') && gr.includes('#gif-editor{background:var(--bg);border-radius:10px;overflow:hidden}'), 'GIF 编辑器不接共享配方');
  const vi = read('video-indicator.css');
  assert.ok(vi.includes('.bar{width:100%;height:100%;display:flex;align-items:center;gap:10px;padding:0 14px;background:#fbf8f2;background:var(--ui-paper);border:0;border-radius:10px;overflow:hidden;box-shadow:inset 0 1px 0 rgba(255,255,255,.9),inset 0 0 0 1px rgba(227,220,205,.75)}'), '透明窗卡片保留纸面与 10px 圆角，加奶白轻描边');
  assert.ok(vi.includes('#clock{flex:none;padding:2px 8px;border:1px solid #b5d9c4;border-radius:var(--ui-r-3,8px)') && vi.includes('.dot{width:8px;height:8px;flex:none;border-radius:50%;background:var(--ui-mint,#4f8f77)}'), '时钟浅绿边与采屏圆点信号色原样');
  assert.ok(vi.includes('button{display:inline-flex;align-items:center;justify-content:center;gap:5px;border:1px solid transparent;border-radius:var(--ui-r-3,8px);background:transparent'), '取消是幽灵次操作');
  assert.ok(vi.includes('#start,#stop{border-radius:var(--ui-r-2,10px);background:#4f8f77;background:var(--ui-primary,linear-gradient(180deg,#5b9f87 0%,#4b8d74 100%));border-color:transparent;color:var(--ui-on-primary,#fffdf8)'), '采屏开始/停止是薄荷梯度主按钮');
  assert.ok(vi.includes('#pause{border-radius:var(--ui-r-2,10px);background:var(--ui-mint-soft,#eaf2ec);border-color:transparent;color:var(--ui-selected-ink,#3f7561);font-weight:600}'), '录制中暂停是薄荷浅底深字次操作');
  assert.ok(vi.includes('@media(max-width:400px){.bar{gap:6px;padding:0 10px}#clock{padding:2px 6px}.actions{gap:4px}}'), '极窄只收紧间距与计时内边距');
  assert.ok(gr.includes('@media(max-width:380px){#record{padding:0 10px}#record .row{gap:4px}#record .actions{gap:4px}#record .action-group{gap:3px}#record .action-group + .action-group{padding-left:5px}#timer{padding:2px 6px}}'), 'GIF 极窄只收紧间距与计时内边距，不动按钮点击区');
  const theme = read('theme.css');
  assert.ok(theme.includes('body:has(> main.bar) #pause{background:#355747;border-color:transparent;color:#b6dbc6}') && !/body:has\(> main\.bar\) #start[^{]*#pause[^{]*\{[^}]*#b6dbc6/.test(theme), '深色镜像：暂停是暗薄荷次操作，主按钮只留给开始/停止');
  assert.ok(vi.includes('.audio-option:has(input:checked){background:var(--ui-selected,linear-gradient(180deg,#eaf5ef 0%,#ddeee5 100%));color:var(--ui-selected-ink,#3f7561)}'), '音源选中走薄荷选中底');
  assert.ok(vi.includes('html,body{margin:0;width:100%;height:100%;background:transparent'), '根节点保持透明');
  for (const html of ['scroll-bar.html', 'gif-recorder.html', 'video-indicator.html', 'selection.html']) {
    assert.doesNotMatch(read(html), /<body[^>]*data-ui=/, html + ' 不写 data-ui，不开共享配方/svg 基线');
    assert.equal([...read(html).matchAll(/<link[^>]*href="([^"]+)"/g)].map(m => m[1])[0], 'ui.css', html + ' 令牌表排最前');
  }
  assert.ok(read('scroll-bar.html').includes('class="ic"') && read('gif-recorder.html').includes('class="ic"'), '线性小图标只进这两条浮条按钮');
  const sel = read('selection.css');
  assert.ok(sel.includes('background:var(--ui-paper);color:var(--ui-ink);') && sel.includes('#hint{position:fixed;top:var(--hint-top,18px);left:50%;transform:translateX(-50%);margin:0;padding:8px 16px;border-radius:var(--ui-r-2);background:var(--ui-paper)'), '提示条/提示只用共享令牌');
  // AB14 工具条：外圆角 14、按钮统一 8（圆角开关/收藏/箭头/复制）、主按钮梯度、无共享配方类名；不再做全药丸。
  assert.ok(sel.includes('#actions{position:fixed;z-index:2;display:flex;align-items:center;flex-wrap:wrap;gap:1px;max-width:calc(100vw - 12px);padding:6px;border-radius:14px;background:linear-gradient(180deg,rgba(255,254,250,.9) 0%,rgba(255,251,244,.78) 100%)'));
  assert.ok(sel.includes('#actions button{min-height:30px;border:1px solid transparent;border-radius:8px;'));
  assert.ok(sel.includes('#actions #copy{gap:5px;margin-left:2px;padding:0 13px 0 14px;border-radius:8px;'));
  assert.ok(sel.includes('#actions #copy-rounded{border-radius:8px;color:#56665d}'));
  assert.ok(sel.includes('#actions #favorite[aria-pressed="true"] .bar-star{color:#357a63;fill:currentColor}'));
  assert.ok(sel.includes('#actions #favorite[aria-pressed="true"]{color:#357a63;background:transparent;box-shadow:none}'), '收藏亮起只填星不铺底');
  assert.ok(sel.includes('#actions #favorite-more[aria-expanded="true"]{background:rgba(79,143,119,.085);color:#3f7561}'), '箭头展开跟普通悬停同一种淡底');
  assert.equal(/#actions \.bar-(ic|caret|enter|star)\{[^}]*stroke-width:/.test(sel), true);
});

test('纯捕获/遮罩/录制叠加层与边框只审查未改：不引用共享令牌、颜色与透明度保持原样', () => {
  assert.equal(read('scroll-mask.css').includes('--ui-'), false);
  assert.ok(read('scroll-mask.css').includes('background:rgba(10,31,25,.34)'), '采集遮罩同选区遮罩色，不动');
  assert.equal(read('video-mask.css').includes('--ui-'), false);
  assert.equal(read('video-overlay.html').includes('--ui-'), false);
  const frame = read('gif-frame.html');
  assert.ok(frame.includes('border: 2px solid #63ad8b') && frame.includes('background: transparent'), '录制范围边颜色/透明底原样');
  assert.equal(frame.includes('--ui-'), false);
  const sel = read('selection.css');
  assert.ok(sel.includes('background:rgba(10,31,25,.34)'), '选区遮罩 alpha 未改');
  assert.ok(read('theme.css').includes("约束：每页在自身样式之后引入"), '主题文件约束说明保留');
});
