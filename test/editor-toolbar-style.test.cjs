'use strict';
// 图片编辑器的表面契约：工具条分组用轻分隔不堆框、次操作幽灵、选中=薄荷选中底+深薄荷字+细内环、
// 实心薄荷梯度只留给 ie-primary，圆角按 14/10/8 层次。只读 CSS 文本；真实亮/暗/窄窗渲染由 Edge 脚本另测。
const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const css=fs.readFileSync(path.join(__dirname,'../renderer/image-editor.css'),'utf8');
const code=css.replace(/\/\*[\s\S]*?\*\//g,'');
const rules=[...code.matchAll(/([^{}]+)\{([^{}]*)\}/g)].map(([,head,body])=>({head:head.trim().split(',').map(part=>part.trim()).filter(Boolean),body}));
// 同一个选择器可能分几条写（例如主按钮的梯度与高光分两条），合起来看声明。
const block=selector=>rules.filter(rule=>rule.head.includes(selector)).map(rule=>rule.body).join(' | ');

test('选中按钮是薄荷选中底 + 深薄荷字 + 细内环，悬停只加深选中底，不串用主按钮的深底',()=>{
  const rule=block('.image-editor button[aria-pressed=true]');
  assert.ok(rule,'要有统一的选中按钮规则');
  assert.match(rule,/background:var\(--ie-selected\)/,'选中是薄荷选中底令牌');
  assert.match(rule,/color:var\(--ie-selected-ink\)/,'选中文字是深薄荷');
  assert.match(rule,/box-shadow:inset 0 0 0 1px var\(--ie-selected-ring\)/,'选中有一圈细内环');
  const hover=block('.image-editor button[aria-pressed=true]:hover:not(:disabled)');
  assert.ok(hover,'要单独写选中按钮的悬停');
  assert.match(hover,/background:var\(--ie-selected-hover\)/,'悬停是选中底再深一档');
  assert.match(hover,/color:var\(--ie-selected-ink\)/,'图标继承文字颜色，同步保持可读');
  assert.match(css,/button\.ie-primary:hover:not\(:disabled\)\{background:var\(--ui-primary-hover\)/,'主操作按钮悬停仍保留深底浅字（共享令牌）');
  assert.match(css,/button\.ie-primary:active:not\(:disabled\)\{background:var\(--ui-primary-active\)/,'主操作按钮按下再深一档（共享令牌）');
  // 面包屑外的选中块（笔头分段/预览标记/圆角勾选/行）不能让悬停规则把它们涂回灰底。
  assert.match(block('.image-editor .ie-shape:hover:not(:disabled):not([aria-pressed=true])'),/background:var\(--ie-hover\)/,'笔头分段只在未选中时走悬停底');
  assert.match(block('.image-editor .ie-view-actions button:not([aria-pressed=true])'),/color:var\(--ie-muted\)/,'缩放/预览标记只在未按下时是淡字');
  assert.match(block('.image-editor .ie-swatch[aria-pressed=true]:hover:not(:disabled)'),/background:transparent/,'色块选中后悬停不画底');
});

test('令牌接共享基础：选中/悬停/细线/警示都从 --ui-* 别名来，不新开裸色',()=>{
  const root=block('.image-editor');
  for(const pair of ['--ie-line-soft:var(--ui-line-soft)','--ie-hover:var(--ui-hover)','--ie-selected:var(--ui-selected)','--ie-selected-hover:var(--ui-selected-hover)','--ie-selected-ink:var(--ui-selected-ink)','--ie-selected-ring:var(--ui-selected-ring)','--ie-mint-strong:var(--ui-mint)','--ie-warn:var(--ui-warn)','--ie-warn-soft:var(--ui-warn-soft)']){
    assert.ok(root.includes(pair),'编辑器令牌别名 '+pair);
  }
  assert.equal((code.match(/@media\s*\(prefers-color-scheme:\s*dark\)/g)||[]).length,1,'深色只补一条限域补丁，其余仍归 theme.css');
  const dark=code.slice(code.indexOf('@media (prefers-color-scheme: dark)'));
  assert.match(dark,/body\[data-ui\] \.image-editor button\[aria-pressed=true\][^{]*\{color:var\(--ui-selected-ink\)\}/,'深色只补编辑窗（body[data-ui]）的选中字色，让回共享镜像');
  assert.equal(/--ie-[a-z-]+:#[0-9a-f]{3,8}/.test(code),false,'编辑器里不写死颜色令牌');
});

test('工具条按组分隔不堆框：组间轻分隔线，工具/补充说明/历史/缩放都是无框幽灵',()=>{
  assert.match(block('.image-editor .ie-tool-group+.ie-tool-group'),/padding-left:16px;border-left:1px solid var\(--ie-line-soft\)/,'分组只用轻分隔线');
  assert.match(block('.image-editor .ie-tool'),/border-radius:var\(--ui-r-3\)/,'工具按钮走分段层 8px');
  assert.equal(/\.image-editor \.ie-tool\{[^}]*border:1px solid/.test(code),false,'工具按钮不再套框');
  assert.match(block('.image-editor .ie-tool-quiet'),/color:var\(--ie-muted\);border-color:transparent;background:transparent/,'补充说明是幽灵按钮');
  assert.match(block('.image-editor .ie-outline'),/border-color:transparent;background:transparent;color:var\(--ie-muted\)/,'顶栏次操作是幽灵按钮');
  assert.match(block('.image-editor .ie-header .ie-history .ie-tool'),/border-radius:var\(--ui-r-3\);color:var\(--ie-muted\)/,'顶栏撤销/重做是幽灵 8px');
  assert.equal(/ie-history \.ie-tool\{[^}]*background:var\(--ie-mint\)/.test(code),false,'历史按钮不再垫薄荷底块');
  assert.equal(/ie-help-toggle\{[^}]*background:var\(--ie-white\)/.test(code),false,'快捷键开关不再画白底框');
  assert.match(block('.image-editor .ie-view-actions button'),/border-radius:var\(--ui-r-3\)/,'缩放与预览标记 8px');
  assert.match(block('.image-editor .ie-shape'),/border:1px solid var\(--ie-line\);border-radius:var\(--ui-r-3\);background:var\(--ie-white\)/,'笔头分段默认纸卡细边 8px');
});

test('主按钮唯一：实心薄荷梯度只在 ie-primary，圆角 10px 带顶部高光',()=>{
  const withGradient=rules.filter(rule=>/linear-gradient/.test(rule.body)).flatMap(rule=>rule.head);
  assert.deepEqual(withGradient.filter(sel=>sel!=='.image-editor button.ie-primary'),[],'除了 ie-primary 不自写实心渐变（选中底用共享 --ui-selected 令牌）');
  assert.match(css,/\{background:var\(--ui-primary\);border-color:transparent;color:var\(--ui-on-primary\)\}/,'主按钮仍走共享薄荷梯度');
  assert.match(block('.image-editor button.ie-primary'),/border-radius:var\(--ui-r-2\);font-weight:var\(--ui-fw-3\)/,'主按钮 10px + 600');
  assert.match(block('.image-editor button.ie-primary'),/box-shadow:inset 0 1px 0 var\(--ui-sheen\)/,'主按钮有顶部高光');
  assert.match(block('.image-editor .ie-card-foot .ie-done'),/background:var\(--ie-selected\);color:var\(--ie-selected-ink\)/,'卡内「完成」走选中底，不抢主按钮梯度');
});

test('圆角层次 14/10/8：卡片与面板 14、按钮与输入 10、行/分段/选中块 8',()=>{
  assert.match(block('.image-editor .ie-note-bubble'),/border-radius:var\(--ui-r-1\)/,'便签卡 14');
  assert.match(block('.image-editor .ie-help'),/border-radius:var\(--ui-r-1\)/,'帮助面板 14');
  assert.match(block('.image-editor .ie-note-card.ie-ocr-panel'),/border-radius:var\(--ui-r-1\)/,'提取文字面板 14');
  assert.match(block('.image-editor button'),/border-radius:var\(--ui-r-2\)/,'按钮默认 10');
  assert.match(block('.image-editor textarea'),/border-radius:var\(--ui-r-2\)/,'文本域 10');
  assert.match(block('.image-editor input[type=number]'),/border-radius:var\(--ui-r-2\)/,'数字输入 10');
  assert.match(block('.image-editor .ie-quiet'),/border-radius:var\(--ui-r-3\)/,'卡内文字按钮 8');
  assert.match(block('.image-editor .ie-bubble-relation-item'),/border-radius:var\(--ui-r-3\)/,'关联行 8');
  assert.match(block('.image-editor .ie-target-chip'),/border-radius:var\(--ui-r-3\)/,'目标行 8');
  const legacy=rules.filter(rule=>!rule.head.includes('.image-editor .ie-marker-note')&&/border-radius:6px/.test(rule.body)).flatMap(rule=>rule.head);
  assert.deepEqual(legacy,[],'旧的 6px 圆角已清干净（图上批注便签的 6px 是内容层叠加，原样）');
  assert.match(block('.image-editor .ie-marker-note'),/border-radius:6px/,'图上批注便签原样');
});

test('选中不改画布/原图/坐标与滚轮路径：滚动区、标记层、笔刷光标、画布底色原样',()=>{
  assert.match(css,/\.image-editor \.ie-scroll\{position:absolute;inset:0;overflow:auto;overscroll-behavior:contain;scrollbar-width:auto;scrollbar-color:#b5c8b8 #efe9dd;touch-action:none\}/,'画布滚动区原样');
  assert.match(block('.image-editor .ie-workspace'),/background:#f1efe6/,'画布底色原样（深色仍归 theme.css）');
  assert.match(block('.image-editor .ie-brush-cursor'),/border:1\.5px solid white;border-radius:4px;box-shadow:0 0 0 1\.5px #244e43,inset 0 0 0 1\.5px #244e43/,'马赛克光标原样');
  assert.match(block('.image-editor .ie-marker'),/background:#20382e/,'批注编号是内容层叠加，颜色原样');
  assert.equal(/\.ie-marker[^{]*\{[^}]*var\(--ui-selected/.test(code),false,'选中令牌不落到画布标记上');
});
