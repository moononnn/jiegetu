'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const css = fs.readFileSync(path.join(__dirname, '../renderer/selection.css'), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '');
const editorCss = fs.readFileSync(path.join(__dirname, '../renderer/image-editor.css'), 'utf8');
const block = selector => {
  const match = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, head]) => head.trim() === selector);
  assert.ok(match, selector);
  return match[2];
};
test('长图预览仅背景半透明，不降低整层或截图的不透明度', () => {
  const viewer = block('#image-viewer');
  assert.match(viewer, /background:rgba\(10,31,25,\.34\)/);
  assert.doesNotMatch(viewer, /(?:^|;)opacity:/);
  const image = block('#viewer-image');
  assert.match(image, /background:#fbf8f2/);
  assert.doesNotMatch(image, /(?:^|;)opacity:/);
});
test('顶栏不再整屏铺实色，控件和提示各保留可读底色', () => {
  assert.match(block('.viewer-header'), /background:transparent/);
  assert.match(block('.viewer-controls'), /background:#fbf8f2/);
  assert.match(block('#viewer-status'), /width:max-content/);
});
test('仅移除滚动区整屏系统焦点边线，保留局部键盘焦点提示与按钮轮廓', () => {
  assert.match(block('#viewer-scroll:focus'), /outline:none/);
  assert.match(block('body:has(#viewer-scroll:focus-visible) #viewer-status'), /box-shadow:0 0 0 2px #b5d9c4/);
  assert.match(block('.viewer-controls button:focus-visible'), /outline:3px solid #d98aa0/);
  assert.match(block('#viewer-scroll'), /cursor:grab/);
  // 图片编辑窗的画布滚动区也不画整屏焦框：滚轮滚动时内容会盖过焦框，看起来像图片穿过了边框。
  assert.match(editorCss, /\.image-editor \.ie-scroll:focus-visible\{outline:none\}/, '编辑画布焦点不出粉框');
  assert.doesNotMatch(editorCss, /:is\(button,input,\.ie-scroll,textarea\):focus-visible/, '焦点框规则不再包含 .ie-scroll');
});
test('预览打开时隐藏底下缩略图及旧遮罩，关闭时由CSS自动恢复', () => {
  for (const id of ['long-preview', 'hint', 'veil', 'box']) {
    assert.ok(css.includes(`body:has(#image-viewer:not([hidden])) #${id}`));
  }
  assert.match(css, /#box\{visibility:hidden\}/);
  assert.match(css, /@media\(max-width:640px\).*max-width:calc\(100% - 32px\)/);
});
test('关系下拉用原生 base-select 定制成纸白/浅绿，只作用于它、不加动画、不外溢', () => {
  // 注释里也会提到 ::picker，先去掉注释再查规则。
  const code = editorCss.replace(/\/\*[\s\S]*?\*\//g, '');
  const start = code.indexOf('@supports (appearance:base-select)');
  assert.ok(start >= 0, '高级规则要在 @supports (appearance:base-select) 里');
  let depth = 1, end = -1;
  const from = code.indexOf('{', start) + 1;
  for (let i = from; i < code.length; i += 1) {
    if (code[i] === '{') depth += 1;
    else if (code[i] === '}') { depth -= 1; if (depth === 0) { end = i; break; } }
  }
  assert.ok(end > from, '@supports 块要配平');
  const section = code.slice(from, end);
  const rule = (selector, source = section) => {
    const match = source.match(new RegExp(selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '\\{([^{}]*)\\}'));
    assert.ok(match, selector);
    return match[1];
  };
  const scope = '.image-editor select[data-setting="relation"]';
  // select 与 picker 必须同时 base-select，谈层才接管；不支持时退回原生 select。
  assert.equal((section.match(/appearance:base-select/g) || []).length, 2, '刚好两处 base-select：select 与 ::picker(select)');
  assert.match(rule(scope), /appearance:base-select/);
  assert.match(rule(`${scope}::picker(select)`), /appearance:base-select/);
  // 弹层：纸白底、细绿边、小阴影、内留白 4px、与锚点间距 4px，不做动画也不靠 fixed 坐标。
  const picker = rule(`${scope}::picker(select)`);
  assert.match(picker, /background:var\(--ie-paper\)/);
  assert.match(picker, /border:1px solid var\(--ie-edge\)/);
  assert.match(picker, /box-shadow:0 6px 18px/);
  assert.match(picker, /padding:4px/);
  assert.match(picker, /margin-block-start:4px/);
  assert.doesNotMatch(picker, /position:fixed/, '不强制定位，留给 top layer 自己避让');
  // 选项：舒适行高、圆角，hover 与 checked 同主题浅绿 + 深绿字，不出系统蓝、不被禁用透明度带累。
  const option = rule(`${scope} option`);
  assert.match(option, /min-height:30px/);
  assert.match(option, /border-radius:[4-6]px/);
  assert.match(option, /background:var\(--ie-paper\)/);
  assert.match(option, /opacity:1/);
  for (const state of ['option:hover', 'option:checked']) {
    const decls = rule(`${scope} ${state}`);
    assert.match(decls, /background:var\(--ie-mint\)/, state);
    assert.match(decls, /color:var\(--ie-ink\)/, state);
    assert.doesNotMatch(decls, /#(?:0{0,2}0?0?ff|1a73e8|0b57d0)/i, `${state} 不能回到系统蓝`);
  }
  assert.match(rule(`${scope} option::checkmark`), /color:var\(--ie-ink\)/, '勾标用主题色');
  // 不加动画：即时响应，不慢弹。
  assert.doesNotMatch(section, /\banimation\b/);
  assert.doesNotMatch(section, /transition:(?!none)[^;]*/);
  // 不外溢：这一块每条规则的头部都限定在这一个下拉上，且只在编辑器根内。
  const heads = section.split('\n').map(line => line.trim()).filter(line => line.includes('{'))
    .map(line => line.slice(0, line.indexOf('{')));
  assert.ok(heads.length >= 5);
  for (const head of heads) {
    assert.ok(head.startsWith('.image-editor '), `只在编辑器内：${head}`);
    assert.match(head, /select\[data-setting="relation"\]/, `只限关系下拉：${head}`);
  }
  for (const line of code.split('\n')) {
    if (!/::picker|(?:^|[\s,{])option\b/.test(line)) continue;
    assert.match(line, /select\[data-setting="relation"\]/, `弹层/选项样式不能写到全局：${line}`);
  }
  assert.match(rule(scope, code), /height:30px/, '不支持 base-select 时也有 30px 高的原生下拉');
  assert.match(rule(`${scope}:focus-visible`, code), /outline:2px solid var\(--ie-focus\)/);
  assert.match(code, /\.image-editor select\{height:26px/, '原全局 select 兜底规则保留，原样不动');
});

test('预览与 GIF 预览把动作、输出、退出分组，输出统一为保存→另存→复制且复制是主按钮', () => {
  const selectionHtml = fs.readFileSync(path.join(__dirname, '../renderer/selection.html'), 'utf8');
  const recorderHtml = fs.readFileSync(path.join(__dirname, '../renderer/gif-recorder.html'), 'utf8');
  const recorderCss = fs.readFileSync(path.join(__dirname, '../renderer/gif-recorder.css'), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '');
  // 分组容器存在，且 CSS 只用间距/分隔线分组，不用 order 把 Tab 顺序和视觉顺序掰开。
  for (const [name, html] of [['selection', selectionHtml], ['gif-recorder', recorderHtml]]) {
    assert.match(html, /class="action-group" role="group"/, `${name} 要有后续操作分组`);
    assert.match(html, /class="action-group action-output" role="group"/, `${name} 要有输出分组`);
    assert.match(html, /class="action-group action-exit" role="group"/, `${name} 要有退出分组`);
  }
  assert.match(block('#actions .action-group + .action-group'), /border-left:1px solid/);
  assert.doesNotMatch(css, /(?:^|[;{\s])order:/, '选择条不靠 order 重排');
  assert.doesNotMatch(recorderCss, /(?:^|[;{\s])order:/, 'GIF 预览不靠 order 重排');
  // GIF 预览输出顺序仍是另存 → 保存 → 复制；退出（重新框选 / 关闭）在其后。
  const [gifSave, gifSaveAs, gifCopy] = ['save', 'save-as', 'copy'].map(id => recorderHtml.indexOf(`id="${id}"`));
  assert.ok(gifSaveAs > 0 && gifSaveAs < gifSave && gifSave < gifCopy, 'gif-recorder 输出顺序必须是另存 → 保存 → 复制');
  // 选区按定稿样板：保存主按钮在前，另存并复制收进保存旁箭头菜单，复制仍是最后一颗主按钮。
  const [selSave, selSaveAs, selCopy] = ['save', 'save-as', 'copy'].map(id => selectionHtml.indexOf(`id="${id}"`));
  assert.ok(selSave > 0 && selSave < selSaveAs && selSaveAs < selCopy, '选区：保存主按钮 → 箭头菜单里的另存 → 复制');
  assert.match(selectionHtml, /id="save-more"[^>]*aria-controls="save-menu"[^>]*>[\s\S]*id="save-menu"[^>]*role="menu"[^>]*><button id="save-as"/, '另存并复制在保存旁箭头菜单里');
  assert.ok(selectionHtml.indexOf('id="retake"') > selectionHtml.indexOf('id="copy"'), '重新框选放在输出之后');
  assert.ok(recorderHtml.indexOf('id="close"') > recorderHtml.indexOf('id="copy"'), '关闭放在输出之后');
  // 复制是唯一主按钮：选区墨绿实心胶囊（定稿渐变），GIF 预览同层；退出是细边次级。
  const flatCss = css.replace(/\/\*[\s\S]*?\*\//g, '');
  const ruleOf = selector => [...flatCss.matchAll(/([^{}]+)\{([^{}]*)\}/g)]
    .find(([, head]) => head.trim() === selector)?.[2] || '';
  assert.match(block('#actions #copy'), /background:linear-gradient\(180deg,#5b9f87 0%,#4b8d74 100%\)/, '复制仍是墨绿实心主按钮');
  assert.match(ruleOf('#actions #retake'), /border:1px solid/, '退出用细边次级');
  assert.match(recorderCss, /#copy[^{}]*#stop\{[^}]*background:var\(--primary\)/, '录制条主按钮与预览同层：薄荷实心（含两段式的 #start）');
  assert.match(recorderCss, /#cancel,#record-retry\{[^}]*background:var\(--mint\)/, '退出组要看得见');
  assert.match(recorderHtml, /id="close" class="preview-close"/, 'GIF 预览关闭与标题栏同款叉图标');
  assert.match(recorderCss, /\.preview-close\{[^}]*border-color:transparent[^}]*color:var\(--muted\)/, '关闭按钮按预览叉样式，不高亮成主按钮');
  assert.match(recorderCss, /button\{[^}]*background:transparent/, '普通按钮不再是实心主按钮');
});

test('GIF 编辑与图片编辑器共用 header 时：动画没有“另存”出口，时间线不会被工具区挤没', () => {
  const gifCss = fs.readFileSync(path.join(__dirname, '../renderer/gif-editor.css'), 'utf8');
  assert.match(gifCss, /#gif-editor \[data-action="save-as"\]\{display:none!important\}/, '动画里隐藏新加的另存');
  assert.match(gifCss, /#gif-editor \.ge-image\{[^}]*min-height:120px/, '编辑区保留下限，剩下的高度留给时间轴托盘');
  assert.match(gifCss, /#gif-editor \.ge-time\{[^}]*min-height:150px/, '时间栏有保底高度');
  const recorderCss = fs.readFileSync(path.join(__dirname, '../renderer/gif-recorder.css'), 'utf8');
  assert.match(recorderCss, /#frame\{flex:1;min-height:0/, '预览图区自己占满剩余高度');
  assert.doesNotMatch(recorderCss, /\.actions\{[^}]*position:absolute/, '操作不浮在图上');
});

test('分组只在整组按钮都隐藏时收起，单个隐藏不牵连同组还能用的按钮', () => {
  const flat = (file) => fs.readFileSync(path.join(__dirname, `../renderer/${file}`), 'utf8')
    .replace(/\/\*[\s\S]*?\*\//g, '');
  const selectionCss = flat('selection.css');
  const recorderCss = flat('gif-recorder.css');
  // 语义：组里还有任何一个可见直接按钮就留着整组；全部 hidden（或没有直接按钮）才 display:none。
  assert.ok(selectionCss.includes('#actions .action-group:not(:has(>button:not([hidden]))){display:none}'),
    '选择条要按“整组都隐藏才收起”判定');
  assert.ok(recorderCss.includes('.action-group:not(:has(>button:not([hidden]))){display:none}'),
    'GIF 录制/预览条要按“整组都隐藏才收起”判定');
  // 旧的“任一 hidden 就收起整组”必须已经没有了：它就是 cancel 被 record-retry 带走的根因。
  for (const [name, code] of [['selection.css', selectionCss], ['gif-recorder.css', recorderCss]]) {
    assert.doesNotMatch(code, /\.action-group:has\(>button\[hidden\]\)/, `${name} 不能因单个 hidden 收起整组`);
    // 单个按钮自己还是要消失，否则隐藏状态就失效了。
    assert.match(code, /\[hidden\]\{display:none!important\}/, `${name} 保留单个 [hidden] 的隐藏`);
  }
});

test('收藏是图标按钮不带可见文字，亮灭不撑宽工具条，窄屏仍可换行', () => {
  const html = fs.readFileSync(path.join(__dirname, '../renderer/selection.html'), 'utf8');
  const favorite = html.match(/<button id="favorite"[^>]*>([\s\S]*?)<\/button>/)[1];
  assert.match(favorite, /<svg class="bar-ic bar-star"[^>]*><use href="#i-star"\/><\/svg>/, '收藏只留星形图标');
  assert.doesNotMatch(favorite, /bar-lbl/, '收藏没有可见文字');
  assert.match(favorite, /<span id="favorite-label" class="bar-sr">收藏<\/span>/, '状态文字只留给读屏');
  const sr = block('#actions .bar-sr');
  assert.match(sr, /position:absolute/);
  assert.match(sr, /width:1px;height:1px/);
  assert.match(sr, /clip-path:inset\(50%\)/);
  const star = block('#actions #favorite');
  assert.match(star, /padding:0 6px/, '星标按钮不因文案宽度变化');
  assert.match(star, /border-radius:8px/, '星标用 8px 圆角，不用药丸');
  assert.match(block('#actions #save-more,#actions #favorite-more'), /border-radius:8px/, '保存/收藏箭头同样 8px 圆角，悬停与展开不画小圆环');
  assert.match(block('#actions #favorite[aria-pressed="true"]'), /background:transparent/, '收藏亮起只填星，不铺选中底');
  assert.match(block('#actions #favorite[aria-pressed="true"]'), /box-shadow:none/, '亮起不再套内环');
  assert.doesNotMatch(block('#actions #favorite[aria-pressed="true"]'), /linear-gradient/, '不跟圆角开关抢同一套薄荷底');
  assert.match(block('#actions #favorite[aria-pressed="true"]:hover:not(:disabled)'), /background:rgba\(79,143,119,\.1\)/, '已收藏悬停只有很淡的圆底');
  assert.match(block('#actions #favorite[aria-pressed="true"] .bar-star'), /fill:currentColor/, '亮起时星形填实');
  assert.match(block('#actions #favorite-more[aria-expanded="true"]'), /background:rgba\(79,143,119,\.085\)/, '箭头展开跟普通悬停同一种淡底');
  assert.match(block('#actions #favorite-more[aria-expanded="true"] .bar-caret'), /color:#3f7561/, '箭头展开转深绿');
  const actions = block('#actions');
  assert.match(actions, /display:flex/);
  assert.match(actions, /flex-wrap:wrap/, '真正窄屏仍保留换行');
  assert.match(actions, /max-width:calc\(100vw - 12px\)/);
  assert.match(actions, /border-radius:14px/, '外圆角 14');
  assert.match(block('#actions button'), /border-radius:8px/, '工具条按钮统一 8px 方圆，不再做全药丸');
  assert.match(block('#actions .bar-menu > button'), /border-radius:8px/, '另存菜单项也跟工具条同一 8px 方圆');
  assert.match(block('#actions #copy'), /border-radius:8px/, '复制主按钮跟工具条统一 8px');
  assert.match(block('#actions .bar-menu'), /border-radius:16px/, '另存菜单沿用纸面弹层圆角');
});
test('各页灰色禁用按钮使用普通箭头，不把不可用状态显示成等待指针', () => {
  for (const name of ['style', 'selection', 'scroll-bar', 'gif-recorder', 'image-editor']) {
    const code = fs.readFileSync(path.join(__dirname, `../renderer/${name}.css`), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '');
    assert.doesNotMatch(code, /cursor\s*:\s*(?:wait|progress)\b/, `${name} 不再有等待光标`);
    const selector = name === 'image-editor' ? '.image-editor :disabled' : 'button:disabled';
    const rules = [...code.matchAll(/([^{}]+)\{([^{}]*)\}/g)]
      .filter(([, head]) => head.split(',').some(part => name === 'image-editor'
        ? part.trim() === selector : /(?:^|\s)button:disabled$/.test(part.trim())));
    assert.ok(rules.length, `${name} 保留禁用规则`);
    for (const [, , declarations] of rules) assert.match(declarations, /(?:^|;)\s*cursor\s*:\s*default\b/, `${name} 禁用态仍是普通箭头`);
  }
  const gifCss = fs.readFileSync(path.join(__dirname, '../renderer/gif-editor.css'), 'utf8');
  assert.match(gifCss, /#gif-editor \.ge-segments \.ge-segment:disabled\{cursor:default\}/,
    'GIF片段的高优先级pointer规则也有禁用覆盖');
});

test('编辑器用可见的原生双轴滚动条，控件与标记层避开滚动条', () => {
  assert.match(editorCss, /\.ie-scroll\{[^}]*scrollbar-width:auto/);
  assert.match(editorCss, /\.ie-scroll::-webkit-scrollbar\{width:14px;height:14px\}/);
  assert.match(editorCss, /\.ie-scroll::-webkit-scrollbar-track\{background:#efe9dd/);
  assert.match(editorCss, /\.ie-scroll::-webkit-scrollbar-thumb\{background:#b5c8b8/);
  // 缩放控件已停靠到底栏：不再靠 right/bottom 躲滚动条，也不会浮在画布上盖图。
  assert.doesNotMatch(editorCss, /\.ie-view-actions\{[^}]*position:absolute/);
  assert.doesNotMatch(editorCss, /\.ie-view-actions\{[^}]*(right|bottom):/);
  assert.match(editorCss, /\.ie-marker-layer\{[^}]*inset:0 14px 14px 0/);
});

test('图片编辑器主按钮平时就是绿色，悬停与按下逐级加深', () => {
  assert.match(editorCss, /\.image-editor button\.ie-primary\{background:var\(--ui-primary\);border-color:transparent;color:var\(--ui-on-primary\)\}/, '主按钮走共享薄荷梯度令牌');
  assert.match(editorCss, /\.image-editor button\.ie-primary:hover:not\(:disabled\)\{background:var\(--ui-primary-hover\);border-color:transparent\}/);
  assert.match(editorCss, /\.image-editor button\.ie-primary:active:not\(:disabled\)\{background:var\(--ui-primary-active\);border-color:transparent/);
  assert.doesNotMatch(editorCss, /\.image-editor button\.ie-primary[^{]*\{[^}]*background:var\(--ie-ink\)/, '主按钮不能平时墨黑、悬停才变绿');
  const theme = fs.readFileSync(path.join(__dirname, '../renderer/theme.css'), 'utf8');
  assert.match(theme, /\.image-editor button\.ie-primary:active:not\(:disabled\)\{background:#a9d5bd/, '深色按下也要比悬停深一档');
  // 已接入共享基础的页面（一摞三窗、剪贴板）主按钮按下态统一由 ui.css 的 .primary 配方给（令牌 --ui-primary-active）。
  const uiCss = fs.readFileSync(path.join(__dirname, '../renderer/ui.css'), 'utf8');
  assert.match(uiCss, /\[data-ui\] \.primary:active:not\(:disabled\) \{ background: var\(--ui-primary-active\); \}/, '共享主按钮要有按下态');
  assert.match(uiCss, /--ui-primary-active: linear-gradient\(180deg, #529179 0%, #43806c 100%\)/);
  for (const [file, selector] of [['selection.css', '#actions #copy:active:not\\(:disabled\\)'], ['gif-recorder.css', '#copy:not\\(:disabled\\):active'], ['video-indicator.css', '#start:active:not\\(:disabled\\)']]) {
    const code = fs.readFileSync(path.join(__dirname, '../renderer', file), 'utf8');
    assert.match(code, new RegExp(selector), `${file} 主按钮要按下态`);
  }
  for (const file of ['stash-bar.css', 'stash-text-edit.css', 'clipboard-history.css']) {
    const html = fs.readFileSync(path.join(__dirname, '../renderer', file.replace('.css', '.html')), 'utf8');
    assert.match(html, /href="ui\.css"/, `${file} 接入共享主按钮`);
  }
});
