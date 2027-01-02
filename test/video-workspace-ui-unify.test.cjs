'use strict';
// 视频剪辑 / 跨图批注工作台统一 UI 的静态契约：
// 两页只引 ui.css 令牌、不写 data-ui；次操作改无框幽灵，选中薄荷底深薄荷字，
// 保存主按钮走共享薄荷梯度，面板/按钮/选中 14/10/8，危险色与内容/时间轴语义色保留，
// 深色仍由各页自己的变量块镜像。
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const R = path.join(__dirname, '..', 'renderer');
const read = name => fs.readFileSync(path.join(R, name), 'utf8');
const readCss = name => read(name).replace(/\r\n/g, '\n');

test('视频剪辑：幽灵次操作、选中薄荷底、#save 与确认框主按钮、14/10/8、危险色与时间轴语义色保留', () => {
  const css = readCss('video-editor.css');
  const root = css.match(/:root\{[^}]*\}/)[0];
  // 令牌：新增选中/主按钮别名指向共享令牌，剪辑专属语义色原样。
  for (const pair of ['--selected:var(--ui-selected)', '--selected-ink:var(--ui-selected-ink)', '--selected-ring:var(--ui-selected-ring)',
    '--primary:var(--ui-primary)', '--primary-hover:var(--ui-primary-hover)', '--primary-active:var(--ui-primary-active)', '--on-primary:var(--ui-on-primary)']) {
    assert.ok(root.includes(pair), 'video-editor 令牌别名 ' + pair);
  }
  assert.ok(root.includes('--pink:#b2557a') && root.includes('--rail:#e2e8e3') && root.includes('--keep:#cfe6d8') && root.includes('--play:#17332b'), '时间轴/莓粉语义色不动');
  // 次操作无框幽灵：基础按钮透明底 + 透明框 + 10px；播放/静音图标与裁剪不再带框。
  assert.match(css, /button\{font:inherit;color:var\(--ink\);background:transparent;border:1px solid transparent;border-radius:var\(--ui-r-2\)/);
  assert.match(css, /\.icon\{[^}]*border-color:transparent;border-radius:var\(--ui-r-2\);background:transparent/);
  assert.match(css, /#mode\{color:var\(--mint-deep\)\}/);
  assert.doesNotMatch(css, /#mode\{border-color:var\(--mint-line\)/, '裁剪不再靠堆框主次');
  // 播放是托盘主按钮（34×34 墨绿实心 + 16px 图标，与 GIF 剪辑一致）；静音按下仍是薄荷选中底。
  assert.match(css, /#play\{width:34px;height:34px;min-height:34px;border-radius:var\(--ui-r-2\);background:var\(--play\);color:var\(--surface\)/);
  assert.match(css, /#play svg\{width:16px;height:16px\}/);
  assert.match(css, /#mute\[aria-pressed="true"\]\{background:var\(--selected\);color:var\(--selected-ink\);box-shadow:inset 0 0 0 1px var\(--selected-ring\)\}/);
  assert.doesNotMatch(css, /#play\[aria-pressed="true"\],#mute/, '播放不再靠薄荷选中底表达状态，改换暂停图标');
  // 危险色保留：剪掉这段仍是莓粉底/边/深字。
  assert.match(css, /#confirm-cut\{background:var\(--pink-soft\);border-color:var\(--pink-line\);color:#8d3f5f\}/);
  // 主按钮：#save 与关闭确认的安全项（继续编辑）走共享薄荷梯度；丢弃保持危险色。
  assert.match(css, /#save\{background:var\(--primary\);border-color:transparent;color:var\(--on-primary\);font-weight:600/);
  assert.match(css, /#save:hover:not\(:disabled\)\{background:var\(--primary-hover\)\}/);
  assert.match(css, /#keep-editing\{background:var\(--primary\);border-color:transparent;color:var\(--on-primary\);font-weight:600\}/);
  assert.ok(css.includes('#discard-video{background:#f8e7eb;border-color:#ebc9d4;color:#85465c}'), '丢弃危险色保留');
  // 14/10/8：画布/托盘/确认框 14，按钮/标题栏动作 10。
  assert.match(css, /\.stage\{[^}]*border-radius:var\(--ui-r-1\)/);
  assert.match(css, /\.tray\{[^}]*border-radius:var\(--ui-r-1\)/);
  assert.match(css, /#close-confirm\{[^}]*border-radius:var\(--ui-r-1\)/);
  assert.match(css, /\.titlebar-action\{[^}]*border-radius:var\(--ui-r-2\)/);
  assert.match(css, /\.titlebar-action:hover\{background:var\(--pink-soft\);color:var\(--pink\)\}/, '关闭叉悬停用警示色');
  // 深色仍在自己文件里镜像新变量，旧 #save 深色字覆盖已撤。
  const dark = css.match(/@media \(prefers-color-scheme: dark\) \{[\s\S]*?\n\}/)[0];
  for (const pair of ['--selected: #355747', '--selected-ink: #b6dbc6', '--primary: #b6dbc6', '--primary-hover: #c9e6d6', '--primary-active: #a9d5bd', '--on-primary: #17231f']) {
    assert.ok(dark.includes(pair), 'video-editor 深色镜像 ' + pair);
  }
  assert.doesNotMatch(dark, /#save \{ color: #17231f; \}/, '主按钮深色字走 --on-primary 令牌');
  assert.ok(dark.includes('#play:hover:not(:disabled) { background: #eef7f1; }'), '播放主按钮深色悬停镜像');
  assert.ok(dark.includes('#play:active:not(:disabled) { background: #d2e4d9; }'), '播放主按钮深色按下镜像');
  assert.doesNotMatch(css, /<body[^>]*data-ui=/, '不写 data-ui');
  assert.ok(read('video-editor.html').includes('<body>'), '模板未改，仍不写 data-ui');
});

test('批注工作台：工具条少堆框、次操作幽灵、选中薄荷底 8px、主按钮与面板 14/10、危险色与批注内容原色保留', () => {
  const css = readCss('workspace.css');
  const root = css.match(/:root \{[\s\S]*?\}/)[0];
  for (const pair of ['--ws-selected: var(--ui-selected);', '--ws-selected-hover: var(--ui-selected-hover);', '--ws-selected-ink: var(--ui-selected-ink);',
    '--ws-selected-ring: var(--ui-selected-ring);', '--ws-hover: var(--ui-hover);', '--ws-primary: var(--ui-primary);',
    '--ws-primary-hover: var(--ui-primary-hover);', '--ws-primary-active: var(--ui-primary-active);', '--ws-on-primary: var(--ui-on-primary);',
    '--ws-warn: var(--ui-warn);', '--ws-warn-soft: var(--ui-warn-soft);', '--ws-focus: var(--ui-focus);']) {
    assert.ok(root.includes(pair), 'workspace 令牌别名 ' + pair);
  }
  // 基础按钮变无框幽灵（透明底 + 透明框 + 10px），悬停用共享悬停色。
  assert.match(css, /button \{\n  font: inherit; color: var\(--ws-muted\); background: transparent;\n  border: 1px solid transparent; border-radius: var\(--ui-r-2\);/);
  assert.match(css, /button:hover:not\(:disabled\) \{ background: var\(--ws-hover\); color: var\(--ws-ink\); \}/);
  // 选中：薄荷选中底 + 深薄荷字 + 内环，工具分段 8px；不再用 filter 压亮主按钮。
  assert.match(css, /button\[aria-pressed="true"\] \{\n  background: var\(--ws-selected\); color: var\(--ws-selected-ink\); font-weight: 600;\n  box-shadow: inset 0 0 0 1px var\(--ws-selected-ring\);\n\}/);
  assert.match(css, /button\[aria-pressed="true"\]:hover:not\(:disabled\) \{ background: var\(--ws-selected-hover\); color: var\(--ws-selected-ink\); \}/);
  assert.match(css, /\.ws-tool \{ border-radius: var\(--ui-r-3\); color: var\(--ws-muted\); \}/);
  assert.doesNotMatch(css, /filter: brightness/, '主按钮不再用 filter 提亮');
  // 主按钮（保存整组 / 写好 / 确认框安全项）走共享薄荷梯度，危险动作走警示色。
  assert.match(css, /button\.primary \{\n  background: var\(--ws-primary\); border-color: transparent; color: var\(--ws-on-primary\); font-weight: 600;/);
  assert.match(css, /button\.primary:hover:not\(:disabled\) \{ background: var\(--ws-primary-hover\); color: var\(--ws-on-primary\); \}/);
  assert.match(css, /\.ws-banner-actions #bannerNo \{\n  background: var\(--ws-primary\); border-color: transparent; color: var\(--ws-on-primary\); font-weight: 600;/);
  assert.match(css, /\.ws-danger \{ border-color: var\(--ws-warn\); color: var\(--ws-warn\); background: transparent; \}/);
  assert.match(css, /\.ws-save\[data-tone="failed"\] \{ color: var\(--ws-warn\); \}/);
  assert.match(css, /\.ws-save\[data-tone="saving"\] \{ color: var\(--ws-mint\); \}/);
  // 14/10/8：合成框/确认框 14，按钮与标题输入/文本域 10，工具分段 8。
  assert.match(css, /\.ws-composer \{\n  position: absolute; z-index: 12; width: 320px; padding: 8px;\n  background: var\(--ws-surface\); border: 1px solid var\(--ws-mint\); border-radius: var\(--ui-r-1\);/);
  assert.match(css, /\.ws-banner-panel \{\n  width: min\(380px, 100%\); padding: 20px; background: var\(--ws-surface\);\n  border: 1px solid var\(--ws-line\); border-radius: var\(--ui-r-1\);/);
  assert.match(css, /\.ws-title-input \{\n[\s\S]*?border: 1px solid transparent; border-radius: var\(--ui-r-2\);/);
  assert.match(css, /\.ws-composer textarea \{\n[\s\S]*?border: 1px solid var\(--ws-line\); border-radius: var\(--ui-r-2\);/);
  // 深色仍写在自己文件：新增变量镜像，旧 button.primary 深色字覆盖撤掉。
  const dark = css.match(/@media \(prefers-color-scheme: dark\) \{[\s\S]*?\n\}/)[0];
  for (const pair of ['--ws-selected: #355747;', '--ws-selected-ink: #b6dbc6;', '--ws-hover: #30483d;', '--ws-primary: #b6dbc6;',
    '--ws-primary-hover: #c9e6d6;', '--ws-primary-active: #a9d5bd;', '--ws-on-primary: #17231f;', '--ws-warn: #f4a8b9;', '--ws-warn-soft: #3b2730;', '--ws-focus: #9ed3b6;']) {
    assert.ok(dark.includes(pair), 'workspace 深色镜像 ' + pair);
  }
  assert.doesNotMatch(dark, /button\.primary \{ color: #17231f; \}/, '主按钮深色字走 --ws-on-primary');
  // 批注内容原色与功能几何不动：连线/关系/编号色、图片圆角与底栏 30。
  assert.ok(css.includes('.ws-links .ws-relation { stroke: #b0742c;') && css.includes('.ws-links .ws-relation-text { fill: #8a5517;'), '关系橙线原样');
  // 关系文字在交互层加纸面色细描边（paint-order 先描边再填字），与橙线/浅图重叠仍可认；关系点击带原样保留。
  assert.ok(css.includes('stroke: var(--ws-paper); stroke-width: 3px; paint-order: stroke fill; stroke-linejoin: round;'), '关系文字纸色细描边 + paint-order');
  assert.ok(css.includes('.ws-links .ws-relation-hit { stroke: transparent; stroke-width: 8; fill: none; pointer-events: stroke; cursor: pointer; }'), '关系点击边界保留');
  // 深色关系变量放在基础规则之后，同特异性不再被浅色值盖掉；只作用于画布 SVG 交互层。
  const baseRelation = css.indexOf('.ws-links .ws-relation { stroke: #b0742c;');
  const darkRelation = css.lastIndexOf('@media (prefers-color-scheme: dark)');
  assert.ok(darkRelation > baseRelation, '深色关系覆盖写在基础红线之后');
  assert.match(css.slice(darkRelation), /^@media \(prefers-color-scheme: dark\) \{\n  \.ws-links \.ws-relation, \.ws-links \.ws-pick \{ stroke: #e3a05c; \}\n  \.ws-links \.ws-relation-text \{ fill: #f0bd7e; \}\n\}/);
  // 导出/对照图在 canvas 里用自己的常量画关系，跟页面深色 CSS 不耦合。
  const js = read('workspace.js').replace(/\r\n/g, '\n');
  assert.ok(js.includes("ctx.strokeStyle = '#b0742c';") && js.includes("labelBox(relation.label, relation.text, '#8a5517')"), '导出 canvas 关系色是独立常量');
  assert.equal(/getComputedStyle\([^)]*ws-relation|var\(--ws-/.test(js), false, '导出画布不读页面深色 CSS 变量');
  assert.ok(css.includes('.ws-links .ws-link { stroke: var(--ws-accent);') && css.includes('.ws-links .ws-note { fill: var(--ws-accent);'), '连线/编号仍走 accent');
  assert.ok(css.includes('flex: 0 0 30px; padding: 0 12px;'), '底栏高度 30 不变');
  assert.equal(read('workspace.html').includes('data-ui'), false, '模板未改，仍不写 data-ui');
});
