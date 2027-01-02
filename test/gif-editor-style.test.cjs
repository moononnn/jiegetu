'use strict';
// GIF 剪辑的表面契约：与图片编辑器同一套 ui.css 口径（托盘 14 / 按钮与输入 10 / 片段与选中块 8），
// 播放定位与裁剪次操作幽灵、片段选中=薄荷选中底+深薄荷字+细内环、实心薄荷梯度只留给 ie-primary。
// GIF 页没有 data-ui，深色靠本文件的限域块给 gif 与内嵌编辑器补选中/悬停令牌；时间轴几何与信号色原样。
const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const css=fs.readFileSync(path.join(__dirname,'../renderer/gif-editor.css'),'utf8');
const code=css.replace(/\/\*[\s\S]*?\*\//g,'');
const rules=[...code.matchAll(/([^{}]+)\{([^{}]*)\}/g)].map(([,head,body])=>({head:head.trim().split(',').map(part=>part.trim()).filter(Boolean),body}));
const block=selector=>rules.filter(rule=>rule.head.includes(selector)).map(rule=>rule.body).join(' | ');

test('令牌接共享基础：选中/悬停/细线全指回 --ui-*，gif 里不写实心渐变',()=>{
  const root=block('#gif-editor');
  for(const pair of ['--ge-selected:var(--ui-selected)','--ge-selected-hover:var(--ui-selected-hover)','--ge-selected-ink:var(--ui-selected-ink)','--ge-selected-ring:var(--ui-selected-ring)']){
    assert.ok(root.includes(pair),'gif 令牌别名 '+pair);
  }
  assert.equal(/linear-gradient/.test(code),false,'GIF 里不自己写渐变：主按钮用共享 --ui-primary，选中用共享 --ui-selected');
  assert.equal((code.match(/@media \(prefers-color-scheme: dark\)/g)||[]).length,1,'限域深色块只有一处');
  const dark=code.slice(code.indexOf('@media (prefers-color-scheme: dark)'));
  assert.match(dark,/#gif-editor\{--ge-selected:#355747;--ge-selected-hover:#3e6552;--ge-selected-ink:#b6dbc6;--ge-selected-ring:rgba\(124,195,161,\.22\)\}/,'gif 深色选中令牌跟共享镜像同值');
  assert.match(dark,/#gif-editor \.image-editor\{--ie-selected:#355747;--ie-selected-hover:#3e6552;--ie-selected-ink:#b6dbc6;[^}]*--ie-hover:#30483d;--ie-line-soft:#354a40/,'内嵌编辑器深色补同一组令牌（GIF 页没有 data-ui）');
  assert.match(dark,/#gif-editor \.ge-time \.ge-transport button\{background:transparent;border-color:transparent;color:var\(--ge-ink\)\}/,'深色下播放定位仍是幽灵，不被 theme 画回纸卡框');
  assert.match(dark,/#gif-editor \.ge-time \.ge-transport \[data-ge="play"\]\{background:var\(--ge-play\);color:var\(--ge-surface\)\}/,'深色下播放键仍是实心主按钮（浅底深字）');
  assert.match(dark,/#gif-editor \.ge-segments-block \.ge-segments\{background:var\(--ge-mint-wash\);border-color:transparent\}/,'深色下片段托盘仍是薄荷浅底不画框');
});

test('唯一主按钮：ie-primary 只留 gif 尺寸，梯度与按下都走共享令牌',()=>{
  const primary=block('#gif-editor .ie-exports .ie-primary');
  assert.match(primary,/border-radius:var\(--ui-r-2\)/,'主按钮 10px');
  assert.equal(/background/.test(primary),false,'GIF 不再用 --ge-mint/--ge-mint-deep 覆写主按钮底色');
  assert.equal(/#gif-editor \.image-editor button\.ie-primary:hover[^{]*\{[^}]*background:var\(--ge-/.test(code),false,'主按钮悬停不再换成实心色');
  assert.equal(/#gif-editor \.image-editor button\.ie-primary:active[^{]*\{[^}]*background:#/.test(code),false,'主按钮按下不再写死深绿');
});

test('播放定位与裁剪次操作幽灵：托盘 14px，播放是墨绿实心主按钮，切分薄荷字，删片段危险色',()=>{
  const time=block('#gif-editor .ge-time');
  assert.match(time,/min-height:150px/,'时间栏保底高度不变');
  assert.match(time,/border-radius:var\(--ui-r-1\)/,'托盘 14px');
  assert.match(time,/border:1px solid var\(--ge-line-soft\)/,'托盘只用轻细线');
  assert.match(block('#gif-editor .ge-transport button'),/border:1px solid transparent;border-radius:var\(--ui-r-3\);background:transparent;color:var\(--ge-ink\)/,'播放定位是幽灵 8px');
  assert.match(block('#gif-editor .ge-transport [data-ge="play"]'),/width:34px;height:34px;min-height:34px;padding:0;border-radius:var\(--ui-r-2\);background:var\(--ge-play\);color:var\(--ge-surface\)/,'播放是 34×34 墨绿实心主按钮（与视频剪辑一致）');
  assert.match(block('#gif-editor .ge-transport [data-ge="play"] svg'),/width:16px;height:16px/,'播放三角 16px');
  assert.match(block('#gif-editor .ge-transport [data-ge="play"] .ge-i-pause'),/display:none/,'暂停图标默认藏，播放中才换');
  assert.match(block('#gif-editor .ge-actions button'),/border:1px solid transparent;border-radius:var\(--ui-r-3\);background:transparent;color:var\(--ge-ink\)/,'裁剪动作幽灵');
  assert.match(block('#gif-editor .ge-actions [data-ge="split"]'),/color:var\(--ge-mint-deep\);font-weight:600/,'切分是薄荷字行动作');
  assert.match(block('#gif-editor .ge-actions [data-ge="remove"]'),/color:var\(--ge-pink\)/,'删片段走危险色令牌');
  assert.match(block('#gif-editor .ge-actions [data-ge="remove"]:hover:not(:disabled)'),/background:var\(--ge-pink-soft\);color:var\(--ge-pink\)/,'危险底色只在悬停出现');
  assert.match(block('#gif-editor .ge-actions [data-ge="undo"]'),/margin-left:auto/,'撤销/重做靠右不变');
});

test('片段条：托盘薄荷浅底不画框，片段卡默认无框 8px，选中=薄荷选中底+深薄荷字+细内环',()=>{
  assert.match(block('#gif-editor .ge-segments'),/border:1px solid transparent;border-radius:var\(--ui-r-2\);background:var\(--ge-mint-wash\)/,'托盘 10px 薄荷浅底、不画框');
  assert.match(block('#gif-editor .ge-segments .ge-segment'),/border:1px solid transparent;border-radius:var\(--ui-r-3\);background:var\(--ge-surface\)/,'片段卡 8px 纸面、默认无框');
  const pressed=block('#gif-editor .ge-segments .ge-segment[aria-pressed=true]');
  assert.match(pressed,/background:var\(--ge-selected\);border-color:transparent;box-shadow:inset 0 0 0 1px var\(--ge-selected-ring\);color:var\(--ge-selected-ink\)/,'选中片段=薄荷选中底+细内环+深薄荷字');
  assert.match(block('#gif-editor .ge-segments .ge-segment[aria-pressed=true]>b'),/color:var\(--ge-selected-ink\)/,'片段号跟选中字同色');
  assert.match(block('#gif-editor .ge-segments .ge-segment[aria-pressed=true]:hover:not(:disabled)'),/background:var\(--ge-selected-hover\)/,'选中片段悬停只加深一档');
  assert.match(block('#gif-editor .ge-segments .ge-segment:disabled'),/cursor:default/,'片段禁用仍是普通箭头');
  assert.match(block('#gif-editor .ge-segment:focus-visible'),/outline:2px solid var\(--ge-focus\)/,'片段焦点环保留');
});

test('内嵌编辑器同口径：选中走 gif 的选中令牌，色块选中只亮边，属性行左对齐',()=>{
  assert.match(block('#gif-editor .image-editor button[aria-pressed=true]'),/background:var\(--ge-selected\);color:var\(--ge-selected-ink\);box-shadow:inset 0 0 0 1px var\(--ge-selected-ring\)/,'内嵌编辑器选中=薄荷选中底+细内环');
  assert.match(block('#gif-editor .image-editor button[aria-pressed=true]:hover:not(:disabled)'),/background:var\(--ge-selected-hover\);color:var\(--ge-selected-ink\)/,'内嵌选中悬停只加深一档');
  assert.match(block('#gif-editor .image-editor .ie-swatch[aria-pressed=true]'),/background:transparent;border-color:var\(--ge-selected-ink\)/,'色块选中只亮边');
  assert.match(block('#gif-editor .ie-outline'),/border-radius:var\(--ui-r-2\);color:var\(--ge-muted\)/,'顶栏次级出口幽灵 10px');
  assert.equal(/ie-history \.ie-tool\{[^}]*background:(?!transparent)/.test(code),false,'历史按钮不垫任何有色底（深色也只回透明）');
  assert.match(block('#gif-editor .ie-tool-name'),/flex:none/,'属性行工具名收回 gif-recorder 的全局 strong{flex:1}');
  assert.match(block('#gif-editor .ie-help'),/border-radius:var\(--ui-r-1\)/,'帮助面板 14px');
  assert.match(block('#gif-editor .ie-main'),/border-radius:var\(--ui-r-2\)/,'画布框 10px');
});

test('悬停不压主按钮：不带 #gif-editor 的通用 hover/active 压过 ie-primary，关闭叉悬停走警示色',()=>{
  assert.equal(/#gif-editor \.image-editor button:hover:not\(:disabled\)\{background:var\(--ge-hover\)\}/.test(code),false,'通用 hover 不能压过 ie-primary 的悬停（白字会衬到浅底上）');
  assert.equal(/#gif-editor \.image-editor button:active:not\(:disabled\)/.test(code),false,'通用 active 也不能压过 ie-primary 的按下');
  assert.match(block('#gif-editor .ge-titlebar-action:hover'),/background:var\(--ge-pink-soft\);color:var\(--ge-pink\)/,'关闭叉悬停走警示色');
});

test('时间轴几何与信号色原样：轨道/播放头/切线/高亮/定位输入都不动',()=>{
  assert.match(css,/#gif-editor \.ge-image\{position:relative;inset:auto;z-index:auto;flex:1 1 auto;min-height:120px;min-width:0;background:transparent\}/,'编辑区几何原样');
  assert.match(css,/#gif-editor \.ge-track\{position:relative;height:12px;background:var\(--ge-rail\);border-radius:6px;box-shadow:inset 0 1px 2px #2f3a341a;touch-action:none\}/,'轨道几何原样');
  assert.match(block('#gif-editor .ge-playhead'),/border-left:2px solid var\(--ge-play\)/,'播放头原样');
  assert.match(block('#gif-editor .ge-cut-line'),/background:var\(--ge-pink\)/,'切线莓色原样');
  assert.match(block('#gif-editor .ge-cut-layer'),/pointer-events:none/,'切点层不吃指针');
  assert.match(block('#gif-editor .ge-pick'),/pointer-events:none/,'高亮层不吃指针');
  assert.match(block('#gif-editor .ge-track [data-ge=seek]'),/inset:-10px 0;width:100%;height:32px/,'定位输入点击区原样');
  assert.match(block('#gif-editor .ge-status'),/overflow-wrap:anywhere/,'状态行仍可折行');
  assert.equal(/#gif-editor \.ge-caption/.test(css),false,'常驻教学样式不复现');
});
